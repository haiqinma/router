package channel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/yeying-community/router/internal/admin/model"
)

func TestResolveChannelModelTestTaskTargetsIncludesRuntimeDisabledExplicitModel(t *testing.T) {
	channel := &model.PlatformChannel{}
	channel.SetChannelModels([]model.ChannelModel{
		{
			ChannelId:     "channel-1",
			Model:         "gpt-5.6-sol",
			UpstreamModel: "gpt-5.6-sol",
			Selected:      false,
			Type:          model.ProviderModelTypeText,
			Endpoints:     []string{model.ChannelModelEndpointResponses},
		},
	})

	targets := resolveChannelModelTestTaskTargets(channel, channelModelTestModeSingle, "gpt-5.6-sol", nil, []channelModelTestTargetItem{{
		Model:    "gpt-5.6-sol",
		Endpoint: model.ChannelModelEndpointResponses,
	}})
	if len(targets) != 1 {
		t.Fatalf("targets=%d, want 1", len(targets))
	}
	if targets[0].Row.Model != "gpt-5.6-sol" || targets[0].Row.Endpoint != model.ChannelModelEndpointResponses {
		t.Fatalf("target=%+v", targets[0].Row)
	}
}

func TestExecuteRecoveryTaskCancelsDeletedOrIneligibleChannel(t *testing.T) {
	for _, source := range []string{"runtime", "channel_recovery"} {
		for _, state := range []string{"deleted", "manual", "changed"} {
			t.Run(source+"/"+state, func(t *testing.T) {
				db := newChannelEndpointControllerTestDB(t)
				if state != "deleted" {
					status := model.ChannelStatusManuallyDisabled
					if state == "changed" {
						status = model.ChannelStatusAutoDisabled
						if source == "channel_recovery" {
							status = model.ChannelStatusEnabled
						}
					}
					if err := db.Create(&model.PlatformChannel{Id: "target", Status: status}).Error; err != nil {
						t.Fatal(err)
					}
				}
				payload, _ := json.Marshal(channelModelTestTaskPayload{ChannelID: "target", Model: "gpt-5.4", Endpoint: model.ChannelModelEndpointResponses, RecoverySource: source})
				_, err := executeChannelModelTestTask(context.Background(), &model.AsyncTask{Payload: string(payload)})
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("err=%v, want cancellation", err)
				}
			})
		}
	}
}

func TestRecoveryEnqueueSkipsDeletedOrIneligibleChannel(t *testing.T) {
	for _, source := range []string{"runtime", "channel_recovery"} {
		for _, status := range []int{0, model.ChannelStatusManuallyDisabled, model.ChannelStatusEnabled, model.ChannelStatusAutoDisabled} {
			t.Run(fmt.Sprintf("%s/%d", source, status), func(t *testing.T) {
				db := newChannelEndpointControllerTestDB(t)
				if err := db.AutoMigrate(&model.AsyncTask{}); err != nil {
					t.Fatal(err)
				}
				if status != 0 {
					if err := db.Create(&model.PlatformChannel{Id: "target", Status: status}).Error; err != nil {
						t.Fatal(err)
					}
				}
				created, err := scheduleChannelModelVerification("target", "m", model.ChannelModelEndpointResponses, source, "")
				want := (source == "runtime" && status == model.ChannelStatusEnabled) || (source == "channel_recovery" && status == model.ChannelStatusAutoDisabled)
				if err != nil || created != want {
					t.Fatalf("created=%v want=%v err=%v", created, want, err)
				}
				if want {
					again, err := scheduleChannelModelVerification("target", "m", model.ChannelModelEndpointResponses, source, "")
					if err != nil || again {
						t.Fatalf("dedupe created=%v err=%v", again, err)
					}
				}
			})
		}
	}
}

func TestProbeResultCannotRecreateDeletedChannelRuntime(t *testing.T) {
	for _, source := range []string{"manual", "automatic_probe", "runtime", "channel_recovery"} {
		t.Run(source, func(t *testing.T) {
			db := newChannelEndpointControllerTestDB(t)
			err := persistChannelModelTests("deleted", "probe", []model.ChannelTest{{Model: "m", Endpoint: model.ChannelModelEndpointResponses, Source: source}})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err=%v", err)
			}
			for _, table := range []any{&model.ChannelTest{}, &model.ChannelModelEndpoint{}} {
				var count int64
				if err := db.Model(table).Count(&count).Error; err != nil || count != 0 {
					t.Fatalf("%T count=%d err=%v", table, count, err)
				}
			}
		})
	}
}
