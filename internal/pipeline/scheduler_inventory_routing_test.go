package pipeline

import "testing"

func TestIsSchedulerInventoryRequest_NaturalPhrasings(t *testing.T) {
	match := []string{
		"check your cronjobs",
		"check the cron jobs",
		"what's the status of the scheduler",
		"did the cron jobs run",
		"have the cron jobs run today",
		"show me the cron jobs",
		"list the scheduled jobs",
	}
	for _, m := range match {
		if !isSchedulerInventoryRequest(m) {
			t.Errorf("expected %q to route to the scheduler inventory", m)
		}
	}

	noMatch := []string{
		"how is the weather",
		"write me a poem about cron",    // mentions cron but not an inventory ask
		"create a cron job for backups", // creation, not inventory
	}
	for _, m := range noMatch {
		if isSchedulerInventoryRequest(m) {
			t.Errorf("did not expect %q to route to the scheduler inventory", m)
		}
	}
}
