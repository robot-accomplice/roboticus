package db

import (
	"context"
	"testing"
)

func seedTaskRow(t *testing.T, store *Store, id, phase, parentID, goal string) {
	t.Helper()
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO agent_tasks (id, phase, parent_id, goal) VALUES (?, ?, ?, ?)`,
		id, phase, parentID, goal); err != nil {
		t.Fatalf("seed agent_tasks %s: %v", id, err)
	}
}

func TestTasksRepository_Subtasks(t *testing.T) {
	store := testTempStore(t)
	repo := NewTasksRepository(store)
	ctx := context.Background()

	seedTaskRow(t, store, "parent", "executing", "", "parent")
	seedTaskRow(t, store, "child1", "pending", "parent", "child 1")
	seedTaskRow(t, store, "child2", "pending", "parent", "child 2")

	subs, err := repo.ListSubtasks(ctx, "parent")
	if err != nil {
		t.Fatalf("ListSubtasks: %v", err)
	}
	if len(subs) != 2 {
		t.Errorf("got %d subtasks, want 2", len(subs))
	}
}

func TestTasksRepository_ListByPhase(t *testing.T) {
	store := testTempStore(t)
	repo := NewTasksRepository(store)
	ctx := context.Background()

	seedTaskRow(t, store, "t1", "pending", "", "a")
	seedTaskRow(t, store, "t2", "executing", "", "b")
	seedTaskRow(t, store, "t3", "pending", "", "c")

	pending, err := repo.List(ctx, "pending")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 2 {
		t.Errorf("got %d pending, want 2", len(pending))
	}

	all, _ := repo.List(ctx, "")
	if len(all) != 3 {
		t.Errorf("got %d total, want 3", len(all))
	}
}
