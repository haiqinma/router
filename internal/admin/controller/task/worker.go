package task

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/yeying-community/router/common/helper"
	"github.com/yeying-community/router/common/logger"
	channel "github.com/yeying-community/router/internal/admin/controller/channel"
	"github.com/yeying-community/router/internal/admin/model"
)

const (
	asyncTaskWorkerCount                    = 2
	asyncTaskPollInterval                   = 1200 * time.Millisecond
	runtimeCapabilityRecoveryProbeInterval  = 10 * time.Minute
	runtimeCapabilityRecoveryProbeBatchSize = 100
	channelRecoveryProbeInterval            = 10 * time.Minute
	channelRecoveryProbeBatchSize           = 100
)

// Stop claiming as soon as shutdown starts. Already claimed work keeps its
// lease while draining, up to the HTTP server's shutdown deadline.
func StartAsyncTaskWorkers(pollCtx context.Context, executionCtx context.Context) <-chan struct{} {
	var workers sync.WaitGroup
	done := make(chan struct{})
	go reapExpiredAsyncTasks(pollCtx)
	for i := 1; i <= asyncTaskWorkerCount; i++ {
		workers.Add(1)
		go func(index int) { defer workers.Done(); asyncTaskWorkerLoop(pollCtx, executionCtx, index) }(i)
	}
	go runtimeCapabilityRecoveryProbeLoop(pollCtx)
	go channelRecoveryProbeLoop(pollCtx)
	go func() { workers.Wait(); close(done) }()
	return done
}

func reapExpiredAsyncTasks(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		rows, err := model.FailExpiredAsyncTasksWithDB(model.DB.WithContext(ctx))
		if err != nil {
			logger.SysWarnf("[async-task] recover expired leases: %v", err)
		} else if rows > 0 {
			logger.SysLogf("[async-task] expired tasks=%d", rows)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Stop external work on lost ownership or a cancellation requested on any API.
func maintainTaskLease(ctx context.Context, cancel context.CancelFunc, task *model.AsyncTask, done chan error) {
	defer close(done)
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			ping, stop := context.WithTimeout(ctx, 5*time.Second)
			requested, err := model.RenewAsyncTaskWithDB(model.DB.WithContext(ping), task)
			stop()
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				done <- err
				cancel()
				return
			}
			if requested {
				cancel()
			}
		}
	}
}

func runtimeCapabilityRecoveryProbeLoop(ctx context.Context) {
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		model.RunPeriodicJob("endpoint_recovery", runtimeCapabilityRecoveryProbeInterval, func() {
			created, err := channel.EnqueueRuntimeDisabledCapabilityRecoveryTests(runtimeCapabilityRecoveryProbeBatchSize)
			if err != nil {
				logger.Warn(context.Background(), fmt.Sprintf("[async-task] runtime_capability_recovery_probe_failed error=%q", err.Error()))
			} else if created > 0 {
				logger.Info(context.Background(), fmt.Sprintf("[async-task] runtime_capability_recovery_probe_enqueued count=%d", created))
			}
		})
		timer.Reset(runtimeCapabilityRecoveryProbeInterval)
	}
}

func channelRecoveryProbeLoop(ctx context.Context) {
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		model.RunPeriodicJob("balance_recovery", channelRecoveryProbeInterval, func() {
			created, err := channel.EnqueueInsufficientBalanceChannelRecoveryTests(channelRecoveryProbeBatchSize)
			if err != nil {
				logger.Warn(context.Background(), fmt.Sprintf("[async-task] channel_recovery_probe_failed error=%q", err.Error()))
			} else if created > 0 {
				logger.Info(context.Background(), fmt.Sprintf("[async-task] channel_recovery_probe_enqueued count=%d", created))
			}
		})
		timer.Reset(channelRecoveryProbeInterval)
	}
}

func asyncTaskWorkerLoop(pollCtx, executionCtx context.Context, workerIndex int) {
	for pollCtx.Err() == nil {
		taskRow, err := model.ClaimNextPendingAsyncTaskWithDB(model.DB.WithContext(pollCtx))
		if err != nil {
			logger.Warn(context.Background(), fmt.Sprintf("[async-task] worker=%d claim_failed error=%q", workerIndex, err.Error()))
			time.Sleep(asyncTaskPollInterval)
			continue
		}
		if taskRow == nil {
			time.Sleep(asyncTaskPollInterval)
			continue
		}
		ctx := executionCtx
		if traceID := strings.TrimSpace(taskRow.TraceID); traceID != "" {
			ctx = helper.SetTraceID(ctx, traceID)
		}
		execCtx, cancel := context.WithCancel(ctx)
		leaseCtx, stopLease := context.WithCancel(ctx)
		leaseDone := make(chan error, 1)
		go maintainTaskLease(leaseCtx, cancel, taskRow, leaseDone)
		logger.Info(ctx, fmt.Sprintf("[async-task] worker=%d task_id=%s type=%s status=running", workerIndex, taskRow.Id, taskRow.Type))
		result, execErr := channel.ExecuteAsyncTask(execCtx, taskRow)
		stopLease()
		leaseErr := <-leaseDone
		cancel()
		if executionCtx.Err() != nil {
			return
		}
		if leaseErr != nil {
			logger.SysWarnf("[async-task] task_id=%s renew failed: %v", taskRow.Id, leaseErr)
			continue
		}
		finalStatus := model.AsyncTaskStatusSucceeded
		errorMessage := ""
		if execErr != nil {
			if errors.Is(execErr, context.Canceled) {
				finalStatus = model.AsyncTaskStatusCanceled
				errorMessage = "任务已取消"
			} else {
				finalStatus = model.AsyncTaskStatusFailed
				errorMessage = execErr.Error()
			}
		}
		finishErr := model.FinishAsyncTaskWithDB(model.DB, taskRow, finalStatus, result, errorMessage)
		if finishErr != nil {
			logger.Warn(ctx, fmt.Sprintf("[async-task] worker=%d task_id=%s finish_failed error=%q", workerIndex, taskRow.Id, finishErr.Error()))
			time.Sleep(asyncTaskPollInterval)
			continue
		}
		if execErr != nil {
			if finalStatus == model.AsyncTaskStatusCanceled {
				logger.Info(ctx, fmt.Sprintf("[async-task] worker=%d task_id=%s type=%s status=canceled", workerIndex, taskRow.Id, taskRow.Type))
			} else {
				logger.Warn(ctx, fmt.Sprintf("[async-task] worker=%d task_id=%s type=%s status=failed error=%q", workerIndex, taskRow.Id, taskRow.Type, execErr.Error()))
			}
		} else {
			logger.Info(ctx, fmt.Sprintf("[async-task] worker=%d task_id=%s type=%s status=succeeded", workerIndex, taskRow.Id, taskRow.Type))
		}
	}
}
