package schedule

import (
	"testing"
	"time"
)

// db.Open runs no integrity scan, so a damaged store is found by the daemon's first maintenance
// tick. The first tick must be due at once, not one interval after start.
func TestMaintenanceLoopTask_IntegrityCheckIsDueOnTheFirstTick(t *testing.T) {
	task := &MaintenanceLoopTask{IntegrityInterval: time.Hour}
	if !task.shouldRunIntegrity() {
		t.Fatal("the first tick after start does not run the integrity check")
	}
	task.lastIntegrity = time.Now()
	if task.shouldRunIntegrity() {
		t.Fatal("the check runs again inside its interval")
	}
}
