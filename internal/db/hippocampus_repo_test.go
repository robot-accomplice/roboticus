package db

import (
	"context"
	"strings"
	"testing"
)

func TestHippocampus_GetTable(t *testing.T) {
	store := testTempStore(t)
	reg := NewHippocampusRegistry(store)
	ctx := context.Background()

	// Register a table.
	cols := []ColumnDef{
		{Name: "id", ColType: "TEXT", Nullable: false},
		{Name: "value", ColType: "REAL", Nullable: true, Description: "The value"},
	}
	if err := reg.RegisterTableFull(ctx, "test_table", "A test table", cols, "system", false, "read", 42); err != nil {
		t.Fatalf("RegisterTableFull: %v", err)
	}

	// Get it back.
	entry, err := reg.GetTable(ctx, "test_table")
	if err != nil {
		t.Fatalf("GetTable: %v", err)
	}
	if entry == nil {
		t.Fatal("expected entry, got nil")
	}
	if entry.Description != "A test table" {
		t.Errorf("description = %q", entry.Description)
	}
	if entry.AccessLevel != "read" {
		t.Errorf("access_level = %q, want read", entry.AccessLevel)
	}
	if entry.RowCount != 42 {
		t.Errorf("row_count = %d, want 42", entry.RowCount)
	}
	if len(entry.Columns) != 2 {
		t.Fatalf("columns = %d, want 2", len(entry.Columns))
	}
	if entry.Columns[1].Description != "The value" {
		t.Errorf("col description = %q", entry.Columns[1].Description)
	}

	// Nonexistent returns nil.
	entry, err = reg.GetTable(ctx, "nonexistent")
	if err != nil {
		t.Fatalf("GetTable nonexistent: %v", err)
	}
	if entry != nil {
		t.Error("expected nil for nonexistent")
	}
}

func TestHippocampus_CompactSummary(t *testing.T) {
	store := testTempStore(t)
	reg := NewHippocampusRegistry(store)
	ctx := context.Background()

	if err := reg.RegisterTableFull(ctx, "sessions", "User sessions", nil, "system", false, "read", 50); err != nil {
		t.Fatalf("RegisterTableFull sessions: %v", err)
	}
	if err := reg.RegisterTableFull(ctx, "bot1_data", "Bot data", nil, "bot1", true, "readwrite", 10); err != nil {
		t.Fatalf("RegisterTableFull bot1_data: %v", err)
	}

	summary, err := reg.CompactSummary(ctx)
	if err != nil {
		t.Fatalf("CompactSummary: %v", err)
	}
	if !strings.Contains(summary, "[Database]") {
		t.Error("missing [Database] header")
	}
	if !strings.Contains(summary, "Your tables:") {
		t.Error("missing agent tables section")
	}
	if !strings.Contains(summary, "bot1_data") {
		t.Error("missing agent table name")
	}
	if len(summary) > 1100 {
		t.Errorf("summary too long: %d chars", len(summary))
	}
}

func TestHippocampus_CompactSummary_OmitsWhenOnlySystemTablesExist(t *testing.T) {
	store := testTempStore(t)
	reg := NewHippocampusRegistry(store)
	ctx := context.Background()

	if err := reg.RegisterTableFull(ctx, "sessions", "User sessions", nil, "system", false, "read", 50); err != nil {
		t.Fatalf("RegisterTableFull sessions: %v", err)
	}

	summary, err := reg.CompactSummary(ctx)
	if err != nil {
		t.Fatalf("CompactSummary: %v", err)
	}
	if summary != "" {
		t.Fatalf("CompactSummary with zero agent/knowledge tables = %q, want empty string", summary)
	}
}

func TestHippocampus_Bootstrap(t *testing.T) {
	store := testTempStore(t)
	reg := NewHippocampusRegistry(store)
	ctx := context.Background()

	if err := reg.BootstrapHippocampus(ctx); err != nil {
		t.Fatalf("BootstrapHippocampus: %v", err)
	}

	// Should have discovered system tables.
	tables, err := reg.ListAllTables(ctx)
	if err != nil {
		t.Fatalf("ListAllTables: %v", err)
	}
	if len(tables) == 0 {
		t.Error("expected discovered tables")
	}

	// sessions should be registered with known metadata.
	sessEntry, _ := reg.GetTable(ctx, "sessions")
	if sessEntry == nil {
		t.Fatal("expected sessions in hippocampus")
	}
	if sessEntry.AccessLevel != "read" {
		t.Errorf("sessions access_level = %q, want read", sessEntry.AccessLevel)
	}
}

func TestValidateSQLIdentifier(t *testing.T) {
	tests := []struct {
		input string
		valid bool
	}{
		{"good_name", true},
		{"CamelCase", true},
		{"abc123", true},
		{"", false},
		{"123start", false},
		{"has-dash", false},
		{"has space", false},
		{"has.dot", false},
	}
	for _, tt := range tests {
		err := validateSQLIdentifier(tt.input)
		if (err == nil) != tt.valid {
			t.Errorf("validateSQLIdentifier(%q) = %v, want valid=%v", tt.input, err, tt.valid)
		}
	}
}
