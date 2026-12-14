package model

import (
	"time"

	"github.com/yeying-community/router/common/logger"
	"gorm.io/gorm"
)

// Use a separate connection pool: callbacks may themselves need a business
// connection while PostgreSQL holds the scheduling lock.
var schedulerDB *gorm.DB

type PeriodicJob struct {
	Name          string `gorm:"primaryKey;type:varchar(80)"`
	LastStartedAt int64  `gorm:"not null"`
}

func openSchedulerDB(dsn string) error {
	db, err := chooseDB(dsn)
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	pool.SetMaxOpenConns(4)
	pool.SetMaxIdleConns(1)
	schedulerDB = db
	return nil
}

func RunPeriodicJob(name string, interval time.Duration, run func()) {
	if err := runPeriodicJobWithDB(schedulerDB, DB, name, interval, run); err != nil {
		logger.SysWarnf("[scheduler] job=%s error=%v", name, err)
	}
}

func runPeriodicJobWithDB(lockDB, db *gorm.DB, name string, interval time.Duration, run func()) error {
	return lockDB.Transaction(func(tx *gorm.DB) error {
		var acquired bool
		if err := tx.Raw("SELECT pg_try_advisory_xact_lock(719882, hashtext(?))", name).Scan(&acquired).Error; err != nil || !acquired {
			return err
		}
		now := databaseUnixTime(tx)
		// Commit the interval before starting external work, including on process loss.
		result := db.Exec("INSERT INTO periodic_jobs (name,last_started_at) VALUES (?, "+now+") ON CONFLICT (name) DO UPDATE SET last_started_at = EXCLUDED.last_started_at WHERE periodic_jobs.last_started_at <= EXCLUDED.last_started_at - ?", name, int64(interval/time.Second))
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		run()
		return nil
	})
}
