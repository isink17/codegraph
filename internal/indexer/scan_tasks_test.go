package indexer

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/isink17/codegraph/internal/parser"
	goparser "github.com/isink17/codegraph/internal/parser/golang"
)

func TestProduceFileTasksPathScopeSeparatesMissingCandidates(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tasks := make(chan fileTask, 2)
	missing, err := produceFileTasks(context.Background(), root, []string{"main.go", "gone.go"}, true, nil, nil, parser.NewRegistry(goparser.New()), swiftModuleMap{}, false, tasks)
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != 1 || missing[0] != "gone.go" {
		t.Fatalf("missing=%v, want [gone.go]", missing)
	}
	select {
	case task := <-tasks:
		if task.rel != "main.go" || task.adapter == nil {
			t.Fatalf("task=%+v", task)
		}
	default:
		t.Fatal("producer emitted no task for existing candidate")
	}
}
