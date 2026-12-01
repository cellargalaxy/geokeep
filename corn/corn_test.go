package corn

import "testing"

func TestNewBackupSchedulerValidAndInvalidCron(t *testing.T) {
	scheduler, err := newBackupScheduler("0 4 * * *")
	if err != nil {
		t.Fatalf("expected valid cron expression accepted, got=%+v", err)
	}
	if len(scheduler.Entries()) != 1 {
		t.Fatalf("expected 1 scheduled backup entry, got=%d", len(scheduler.Entries()))
	}

	if _, err := newBackupScheduler("invalid-cron-expr"); err == nil {
		t.Fatalf("expected invalid cron expression rejected")
	}
}
