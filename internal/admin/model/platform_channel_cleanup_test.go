package model

import (
	"net/url"
	"os"
	"testing"

	"github.com/yeying-community/router/common/random"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func newChannelCleanupTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := newProviderMigrationTestDB(t)
	if err := db.AutoMigrate(&PlatformChannel{}, &ChannelModel{}, &ChannelModelEndpoint{}, &ChannelModelEndpointPolicy{}, &ChannelModelAvailability{}, &GroupChannel{}, &GroupModelChannel{}, &AsyncTask{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestRuntimeRecoveryFiltersBeforeLimit(t *testing.T) {
	db := newChannelCleanupTestDB(t)
	for _, row := range []PlatformChannel{
		{Id: "enabled", Name: "enabled", Status: ChannelStatusEnabled},
		{Id: "manual", Name: "manual", Status: ChannelStatusManuallyDisabled},
		{Id: "balance", Name: "balance", Status: ChannelStatusAutoDisabled},
	} {
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for i, id := range []string{"enabled", "manual", "balance", "deleted", "personal:private"} {
		source := "runtime"
		for _, m := range []string{"runtime-model", "manual-model"} {
			if m == "manual-model" {
				source = "manual"
			}
			cm := ChannelModel{ChannelId: id, Model: m, DisabledAt: int64(100 + i), DisabledBy: source}
			ep := ChannelModelEndpoint{ChannelId: id, Model: m, Endpoint: ChannelModelEndpointResponses, DisabledAt: int64(100 + i), DisabledBy: source}
			if err := db.Create(&cm).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&ep).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	alerts, err := ListRecentDisabledChannelModelsWithDB(db, 100)
	if err != nil || len(alerts) != 10 {
		t.Fatalf("unfiltered alerts=%d err=%v", len(alerts), err)
	}
	models, err := ListRecentDisabledChannelModelsWithDB(RuntimeRecoveryCandidates(db), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ChannelId != "enabled" || models[0].Model != "runtime-model" {
		t.Fatalf("models=%+v", models)
	}
	endpoints, err := ListRecentDisabledChannelModelEndpointsWithDB(RuntimeRecoveryCandidates(db), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(endpoints) != 1 || endpoints[0].ChannelId != "enabled" || endpoints[0].Model != "runtime-model" {
		t.Fatalf("endpoints=%+v", endpoints)
	}
}

func TestMigrateOrphanPlatformChannelEndpoints(t *testing.T) {
	assertOrphanPlatformChannelMigration(t, newChannelCleanupTestDB(t))
}

func assertOrphanPlatformChannelMigration(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := db.Create(&PlatformChannel{Id: "disabled", Status: ChannelStatusManuallyDisabled}).Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"deleted", "disabled", "personal:private"} {
		for _, row := range []any{
			&ChannelModelEndpoint{ChannelId: id, Model: "m", Endpoint: ChannelModelEndpointResponses},
			&ChannelModelEndpointPolicy{ID: id, ChannelId: id, Model: "m"},
			&ChannelModelAvailability{ChannelID: id, Model: "m"},
			&GroupChannel{Group: "g", ChannelId: id},
		} {
			if err := db.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, status := range []string{AsyncTaskStatusPending, AsyncTaskStatusRunning, AsyncTaskStatusFailed, AsyncTaskStatusSucceeded, AsyncTaskStatusCanceled} {
		if err := db.Create(&AsyncTask{Id: status, ChannelId: "deleted", Status: status}).Error; err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := runVersionedMigrations(db, "orphan-cleanup-review", []versionedMigration{{Version: "202612142100_orphan_platform_channel_endpoints", Up: migrateOrphanPlatformChannelEndpoints}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []any{&ChannelModelEndpoint{}, &ChannelModelEndpointPolicy{}, &ChannelModelAvailability{}, &GroupChannel{}} {
		var count int64
		if err := db.Model(row).Where("channel_id = ?", "deleted").Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("%T orphan count=%d err=%v", row, count, err)
		}
		if err := db.Model(row).Count(&count).Error; err != nil || count != 2 {
			t.Fatalf("%T remaining=%d err=%v", row, count, err)
		}
	}
	var tasks []AsyncTask
	if err := db.Order("id").Find(&tasks).Error; err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 5 {
		t.Fatalf("lost task history: %d", len(tasks))
	}
	for _, row := range tasks {
		normalizeAsyncTaskRow(&row)
		switch row.Id {
		case AsyncTaskStatusPending:
			if row.Status != AsyncTaskStatusCanceled || row.FinishedAt == 0 {
				t.Fatalf("pending=%+v", row)
			}
		case AsyncTaskStatusRunning:
			if row.Status != AsyncTaskStatusRunning || !row.CancelRequested {
				t.Fatalf("running=%+v", row)
			}
		default:
			if row.Status != row.Id {
				t.Fatalf("terminal modified: %+v", row)
			}
		}
	}
}

func TestPlatformChannelCleanupRollback(t *testing.T) {
	db := newChannelCleanupTestDB(t)
	row := ChannelModelEndpoint{ChannelId: "deleted", Model: "m", Endpoint: ChannelModelEndpointResponses}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	// A later statement fails, so the earlier endpoint deletion must roll back.
	if err := db.Migrator().DropTable(&AsyncTask{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error { return DeletePlatformChannelRuntimeWithDB(tx, []string{"deleted"}) }); err == nil {
		t.Fatal("expected missing-table error")
	}
	var count int64
	if err := db.Model(&ChannelModelEndpoint{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("count=%d err=%v", count, err)
	}
}

func TestPostgresOrphanPlatformChannelMigration(t *testing.T) {
	raw := os.Getenv("ROUTER_TEST_POSTGRES_URL")
	if raw == "" {
		t.Skip("set ROUTER_TEST_POSTGRES_URL for PostgreSQL orphan migration tests")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("expected PostgreSQL test URL")
	}
	root, err := gorm.Open(postgres.Open(raw), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	rootPool, err := root.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer rootPool.Close()
	schema := "router_cleanup_test_" + random.GetUUID()
	if err := root.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Error(err)
		}
	}()
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	db, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.AutoMigrate(&PlatformChannel{}, &ChannelModelEndpoint{}, &ChannelModelEndpointPolicy{}, &ChannelModelAvailability{}, &GroupChannel{}, &GroupModelChannel{}, &AsyncTask{}); err != nil {
		t.Fatal(err)
	}
	assertOrphanPlatformChannelMigration(t, db)
}
