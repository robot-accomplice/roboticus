package turntext

import "testing"

func TestExtractSubtasks_Numbered(t *testing.T) {
	content := "Please do:\n1. Fix the bug\n2. Add tests\n3. Update docs"
	tasks := ExtractSubtasks(content)
	if len(tasks) != 3 {
		t.Fatalf("expected 3 tasks, got %d: %v", len(tasks), tasks)
	}
	if tasks[0] != "Fix the bug" {
		t.Errorf("task[0] = %q", tasks[0])
	}
}

func TestExtractSubtasks_Bulleted(t *testing.T) {
	content := "Tasks:\n- Deploy to staging\n- Run smoke tests\n- Notify team"
	tasks := ExtractSubtasks(content)
	if len(tasks) != 3 {
		t.Fatalf("expected 3 tasks, got %d", len(tasks))
	}
}

func TestExtractSubtasks_Mixed(t *testing.T) {
	content := "1. First thing\n- Second thing\n* Third thing\n2) Fourth thing"
	tasks := ExtractSubtasks(content)
	if len(tasks) != 4 {
		t.Fatalf("expected 4 tasks, got %d: %v", len(tasks), tasks)
	}
}

func TestExtractSubtasks_Empty(t *testing.T) {
	tasks := ExtractSubtasks("")
	if len(tasks) != 0 {
		t.Errorf("expected 0 tasks, got %d", len(tasks))
	}
}

func TestExtractSubtasks_NoTasks(t *testing.T) {
	tasks := ExtractSubtasks("Just a regular paragraph with no list items.")
	if len(tasks) != 0 {
		t.Errorf("expected 0 tasks, got %d", len(tasks))
	}
}
