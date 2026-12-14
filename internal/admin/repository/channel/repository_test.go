package channel

import (
	"testing"

	"github.com/yeying-community/router/internal/admin/model"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newDeletionTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.AutoMigrate(&model.PlatformChannel{}, &model.ChannelModel{}, &model.ChannelModelPriceComponent{}, &model.ChannelTest{}, &model.ChannelModelEndpoint{}, &model.ChannelModelEndpointPolicy{}, &model.ChannelModelAvailability{}, &model.GroupChannel{}, &model.GroupModelChannel{}, &model.AsyncTask{}); err != nil {
		t.Fatal(err)
	}
	original := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = original })
	for _, id := range []string{"keep", "delete-1", "delete-2"} {
		status := model.ChannelStatusManuallyDisabled
		if id == "keep" {
			status = model.ChannelStatusEnabled
		}
		for _, row := range []any{
			&model.PlatformChannel{Id: id, Name: id, Status: status},
			&model.ChannelModel{ChannelId: id, Model: "m"},
			&model.ChannelModelPriceComponent{ChannelId: id, Model: "m", Component: "input"},
			&model.ChannelTest{ChannelId: id, Model: "m"},
			&model.ChannelModelEndpoint{ChannelId: id, Model: "m", Endpoint: model.ChannelModelEndpointResponses},
			&model.ChannelModelEndpointPolicy{ID: id, ChannelId: id, Model: "m"},
			&model.ChannelModelAvailability{ChannelID: id, Model: "m"},
			&model.GroupChannel{Group: "g", ChannelId: id},
			&model.GroupModelChannel{Group: "g", ChannelId: id, Model: "m"},
			&model.AsyncTask{Id: id + "-pending", ChannelId: id, Status: model.AsyncTaskStatusPending},
			&model.AsyncTask{Id: id + "-running", ChannelId: id, Status: model.AsyncTaskStatusRunning},
			&model.AsyncTask{Id: id + "-done", ChannelId: id, Status: model.AsyncTaskStatusSucceeded, Result: "history"},
		} {
			if err := db.Create(row).Error; err != nil {
				t.Fatalf("seed %T: %v", row, err)
			}
		}
	}
	return db
}

func TestDeleteChannelLifecycle(t *testing.T) {
	for _, bulk := range []bool{false, true} {
		name := "single"
		if bulk {
			name = "bulk"
		}
		t.Run(name, func(t *testing.T) {
			db := newDeletionTestDB(t)
			if bulk {
				n, err := DeleteDisabled()
				if err != nil || n != 2 {
					t.Fatalf("n=%d err=%v", n, err)
				}
			} else {
				if err := DeleteByID("delete-1"); err != nil {
					t.Fatal(err)
				}
				if err := DeleteByID("delete-1"); err != nil {
					t.Fatalf("idempotent delete: %v", err)
				}
			}
			want := int64(2)
			if bulk {
				want = 1
			}
			for _, row := range []any{&model.PlatformChannel{}, &model.ChannelModel{}, &model.ChannelModelPriceComponent{}, &model.ChannelTest{}, &model.ChannelModelEndpoint{}, &model.ChannelModelEndpointPolicy{}, &model.ChannelModelAvailability{}, &model.GroupChannel{}, &model.GroupModelChannel{}} {
				var n int64
				if err := db.Model(row).Count(&n).Error; err != nil || n != want {
					t.Fatalf("%T n=%d want=%d err=%v", row, n, want, err)
				}
			}
			var tasks []model.AsyncTask
			if err := db.Find(&tasks).Error; err != nil {
				t.Fatal(err)
			}
			if len(tasks) != 9 {
				t.Fatalf("lost history, tasks=%d", len(tasks))
			}
			for _, task := range tasks {
				deleted := task.ChannelId == "delete-1" || (bulk && task.ChannelId == "delete-2")
				switch task.Id {
				case task.ChannelId + "-pending":
					want := model.AsyncTaskStatusPending
					if deleted {
						want = model.AsyncTaskStatusCanceled
					}
					if task.Status != want {
						t.Fatalf("pending=%+v", task)
					}
				case task.ChannelId + "-running":
					if task.Status != model.AsyncTaskStatusRunning || task.CancelRequested != deleted {
						t.Fatalf("running=%+v", task)
					}
				default:
					if task.Status != model.AsyncTaskStatusSucceeded || task.Result != "history" {
						t.Fatalf("history=%+v", task)
					}
				}
			}
		})
	}
}

func TestDeleteChannelRollsBackOnCleanupFailure(t *testing.T) {
	db := newDeletionTestDB(t)
	if err := db.Migrator().DropTable(&model.ChannelModelAvailability{}); err != nil {
		t.Fatal(err)
	}
	if err := DeleteByID("delete-1"); err == nil {
		t.Fatal("expected failure")
	}
	for _, row := range []any{&model.PlatformChannel{}, &model.ChannelModel{}, &model.ChannelModelEndpoint{}, &model.ChannelModelPriceComponent{}} {
		var count int64
		if err := db.Model(row).Count(&count).Error; err != nil || count != 3 {
			t.Fatalf("%T count=%d err=%v", row, count, err)
		}
	}
}
