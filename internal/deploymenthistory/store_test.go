package deploymenthistory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sampleRecord() Record {
	return Record{
		Environment:            "staging",
		Action:                 "deploy",
		Cluster:                "sample-cluster",
		Service:                "sample-service",
		Container:              "app",
		Image:                  "123456789012.dkr.ecr.us-east-1.amazonaws.com/sample-app@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		PreviousTaskDefinition: "arn:aws:ecs:us-east-1:123456789012:task-definition/sample-app:1",
		TaskDefinition:         "arn:aws:ecs:us-east-1:123456789012:task-definition/sample-app:2",
	}
}

func TestAppendAndListRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".devops", "deployments.jsonl")
	store, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Append(sampleRecord())
	if err != nil {
		t.Fatalf("Append() error = %v", err)
	}
	if record.ID == "" || record.Timestamp.IsZero() || record.SchemaVersion != SchemaVersion || record.Status != "succeeded" {
		t.Fatalf("Append() did not populate record metadata: %+v", record)
	}
	records, err := store.List()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(records) != 1 || records[0].ID != record.ID || records[0].TaskDefinition != record.TaskDefinition {
		t.Fatalf("List() records = %+v, want appended record", records)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() == 0 {
		t.Fatal("history file is empty after append")
	}
}

func TestNoOpRecordsRoundTripAndLegacySameRevisionRecordsAreRecognized(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "history.jsonl"))
	if err != nil {
		t.Fatal(err)
	}

	noOp := sampleRecord()
	noOp.PreviousTaskDefinition = noOp.TaskDefinition
	noOp.NoOp = true
	if _, err := store.Append(noOp); err != nil {
		t.Fatalf("Append(no-op) error = %v", err)
	}

	// Older Phase 6 records did not have a no_op field. Equal source and
	// destination revisions still unambiguously identify them as no-ops.
	legacyNoOp := sampleRecord()
	legacyNoOp.PreviousTaskDefinition = legacyNoOp.TaskDefinition
	if _, err := store.Append(legacyNoOp); err != nil {
		t.Fatalf("Append(legacy no-op) error = %v", err)
	}

	records, err := store.List()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("List() returned %d records, want 2", len(records))
	}
	if !records[0].NoOp || !records[0].IsNoOp() {
		t.Fatalf("explicit no-op marker was not preserved: %+v", records[0])
	}
	if records[1].NoOp || !records[1].IsNoOp() {
		t.Fatalf("legacy same-revision record was not inferred as a no-op: %+v", records[1])
	}
}

func TestListMissingHistoryIsEmpty(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "missing.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	records, err := store.List()
	if err != nil || len(records) != 0 {
		t.Fatalf("List() = %v, %v; want empty history", records, err)
	}
}

func TestListRejectsMalformedHistoryInsteadOfSkippingIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	if err := os.WriteFile(path, []byte("{not-json}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, _ := New(path)
	_, err := store.List()
	if err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Fatalf("List() error = %v, want line-specific corruption error", err)
	}
}

func TestAppendRejectsInconsistentNoOpRecord(t *testing.T) {
	store, _ := New(filepath.Join(t.TempDir(), "history.jsonl"))
	record := sampleRecord()
	record.NoOp = true
	if _, err := store.Append(record); err == nil || !strings.Contains(err.Error(), "no-op history record must keep the same") {
		t.Fatalf("Append() error = %v, want inconsistent no-op record validation error", err)
	}
}

func TestAppendRejectsIncompleteRecord(t *testing.T) {
	store, _ := New(filepath.Join(t.TempDir(), "history.jsonl"))
	_, err := store.Append(Record{Timestamp: time.Now(), Environment: "staging"})
	if err == nil {
		t.Fatal("Append() expected incomplete record error")
	}
}

func TestNewRejectsEmptyPath(t *testing.T) {
	if _, err := New("  "); err == nil {
		t.Fatal("New() expected empty path error")
	}
}
