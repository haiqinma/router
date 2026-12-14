package model

import (
	"errors"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/yeying-community/router/common/random"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Set ROUTER_TEST_POSTGRES_URL to a test database. Each run gets an empty,
// private schema and two independent pools, including when run concurrently.
func TestPostgresWorkerOwnership(t *testing.T) {
	raw := os.Getenv("ROUTER_TEST_POSTGRES_URL")
	if raw == "" {
		t.Skip("set ROUTER_TEST_POSTGRES_URL for PostgreSQL concurrency tests")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("expected a PostgreSQL test URL")
	}
	open := func() *gorm.DB {
		t.Helper()
		db, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		pool, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { pool.Close() })
		return db
	}
	root := open()
	schema := "router_test_" + random.GetUUID()
	if err := root.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Error(err)
		}
	})
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	a, b := open(), open()
	if err := a.AutoMigrate(&AsyncTask{}, &PeriodicJob{}); err != nil {
		t.Fatal(err)
	}
	t.Run("concurrent startup migrations and preserved history", func(t *testing.T) {
		migrations := []versionedMigration{
			{Version: "one", Up: func(tx *gorm.DB) error { return tx.Exec("CREATE TABLE cluster_migration_one (id integer)").Error }},
			{Version: "two", Up: func(tx *gorm.DB) error { return tx.Exec("CREATE TABLE cluster_migration_two (id integer)").Error }},
		}
		ready := make(chan struct{})
		results := make(chan error, 2)
		for _, db := range []*gorm.DB{a, b} {
			go func() { <-ready; results <- runVersionedMigrations(db, "cluster-startup", migrations) }()
		}
		close(ready)
		for range 2 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		if err := runVersionedMigrations(b, "cluster-startup", migrations[:1]); err != nil {
			t.Fatal(err)
		}
		if err := ensureVersionedMigrationsCurrent(a, "cluster-startup", migrations); err != nil {
			t.Fatal(err)
		}
		var count int64
		if err := a.Model(&SchemaMigration{}).Where("scope = ?", "cluster-startup").Count(&count).Error; err != nil || count != 2 {
			t.Fatalf("migration count=%d error=%v", count, err)
		}
	})
	t.Run("failed migration rolls back its scope", func(t *testing.T) {
		migrations := []versionedMigration{
			{Version: "one", Up: func(tx *gorm.DB) error { return tx.Exec("CREATE TABLE cluster_rollback (id integer)").Error }},
			{Version: "two", Up: func(tx *gorm.DB) error { return errors.New("injected migration failure") }},
		}
		if err := runVersionedMigrations(a, "cluster-rollback", migrations); err == nil {
			t.Fatal("expected migration failure")
		}
		if a.Migrator().HasTable("cluster_rollback") {
			t.Fatal("failed scope retained schema changes")
		}
		var count int64
		if err := a.Model(&SchemaMigration{}).Where("scope = ?", "cluster-rollback").Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("failed scope retained migration records: count=%d error=%v", count, err)
		}
		migrations[1].Up = func(tx *gorm.DB) error { return nil }
		if err := runVersionedMigrations(b, "cluster-rollback", migrations); err != nil {
			t.Fatalf("retry failed: %v", err)
		}
	})
	t.Run("concurrent claim and lease expiry", func(t *testing.T) {
		input := AsyncTask{Type: AsyncTaskTypeChannelModelTest, DedupeKey: "same-probe"}
		var tasks [2]AsyncTask
		var claims [2]*AsyncTask
		var wg sync.WaitGroup
		ready := make(chan struct{})
		for i, db := range []*gorm.DB{a, b} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-ready
				row, _, err := CreateOrReuseAsyncTaskWithDB(db, input)
				if err != nil {
					t.Error(err)
				}
				tasks[i] = row
			}()
		}
		close(ready)
		wg.Wait()
		if tasks[0].Id == "" || tasks[0].Id != tasks[1].Id {
			t.Fatalf("dedupe failed: %s %s", tasks[0].Id, tasks[1].Id)
		}
		ready = make(chan struct{})
		for i, db := range []*gorm.DB{a, b} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-ready
				row, err := ClaimNextPendingAsyncTaskWithDB(db)
				if err != nil {
					t.Error(err)
				}
				claims[i] = row
			}()
		}
		close(ready)
		wg.Wait()
		if (claims[0] == nil) == (claims[1] == nil) {
			t.Fatal("expected exactly one owner")
		}
		owner := claims[0]
		if owner == nil {
			owner = claims[1]
		}
		if owner.LeaseToken == "" || owner.Status != "running" {
			t.Fatalf("missing claim")
		}
		// Starting a replacement worker runs this same sweep.
		if n, err := FailExpiredAsyncTasksWithDB(b); err != nil || n != 0 {
			t.Fatalf("valid lease was modified: %d %v", n, err)
		}
		if canceled, err := RenewAsyncTaskWithDB(a, owner); err != nil || canceled {
			t.Fatalf("heartbeat: %v, %v", canceled, err)
		}
		impostor := *owner
		impostor.LeaseToken = random.GetUUID()
		if err := FinishAsyncTaskWithDB(b, &impostor, AsyncTaskStatusSucceeded, "", ""); !errors.Is(err, ErrAsyncTaskLeaseLost) {
			t.Fatalf("foreign finish: %v", err)
		}
		if _, err := CancelAsyncTaskWithDB(b, owner.Id); err != nil {
			t.Fatalf("cross-worker cancellation request: %v", err)
		}
		cancelRequested, err := RenewAsyncTaskWithDB(a, owner)
		if err != nil || !cancelRequested {
			t.Fatalf("heartbeat cancellation request: %v, %v", cancelRequested, err)
		}
		if err := FinishAsyncTaskWithDB(a, owner, AsyncTaskStatusCanceled, "", "cancelled from peer"); err != nil {
			t.Fatalf("finish cancelled task: %v", err)
		}

		_, _, err = CreateOrReuseAsyncTaskWithDB(a, AsyncTask{Type: AsyncTaskTypeChannelModelTest, DedupeKey: "crashed-worker"})
		if err != nil {
			t.Fatal(err)
		}
		stale, err := ClaimNextPendingAsyncTaskWithDB(a)
		if err != nil || stale == nil || stale.LeaseToken == "" {
			t.Fatalf("claim stale-worker fixture: %+v %v", stale, err)
		}
		// Move only this task's persisted deadline into the past.
		if err := a.Model(&AsyncTask{}).Where("id = ?", stale.Id).UpdateColumn("lease_expires_at", 1).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := RenewAsyncTaskWithDB(a, stale); !errors.Is(err, ErrAsyncTaskLeaseLost) {
			t.Fatalf("revived expired lease: %v", err)
		}
		if err := FinishAsyncTaskWithDB(a, stale, AsyncTaskStatusSucceeded, "late", ""); !errors.Is(err, ErrAsyncTaskLeaseLost) {
			t.Fatalf("expired write: %v", err)
		}
		if n, err := FailExpiredAsyncTasksWithDB(b); err != nil || n != 1 {
			t.Fatalf("expired sweep: %d %v", n, err)
		}
		if err := FinishAsyncTaskWithDB(a, stale, AsyncTaskStatusSucceeded, "late", ""); !errors.Is(err, ErrAsyncTaskLeaseLost) {
			t.Fatalf("late finish: %v", err)
		}
		var final AsyncTask
		if err := b.First(&final, "id = ?", stale.Id).Error; err != nil || final.Status != AsyncTaskStatusFailed || final.Result != "" {
			t.Fatalf("unexpected final status %s: %v", final.Status, err)
		}
		if next, err := ClaimNextPendingAsyncTaskWithDB(b); next != nil || err != nil {
			t.Fatalf("unexpected replay: %v", err)
		}
	})
	t.Run("overlapping and staggered schedules", func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		finished := make(chan error, 1)
		go func() {
			finished <- runPeriodicJobWithDB(a, b, "test-scan", time.Minute, func() { close(entered); <-release })
		}()
		select {
		case <-entered:
		case err := <-finished:
			t.Fatalf("job did not start: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("job timed out")
		}
		unexpected := func() { t.Error("duplicate schedule") }
		err := runPeriodicJobWithDB(b, a, "test-scan", time.Minute, unexpected)
		close(release)
		if first := <-finished; first != nil || err != nil {
			t.Fatalf("scheduling error %v / %v", first, err)
		}
		if err := runPeriodicJobWithDB(b, a, "test-scan", time.Minute, unexpected); err != nil {
			t.Fatal(err)
		}
		if err := a.Model(&PeriodicJob{}).Where("name = ?", "test-scan").UpdateColumn("last_started_at", 0).Error; err != nil {
			t.Fatal(err)
		}
		invoked := false
		if err := runPeriodicJobWithDB(b, a, "test-scan", time.Minute, func() { invoked = true }); err != nil || !invoked {
			t.Fatalf("next interval: %v", err)
		}
	})
}
