package main

import (
	"context"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/XLCYun/CodeGraph/internal/contract"
	"github.com/XLCYun/CodeGraph/schema"
)

func invalidGraph() *contract.Failure {
	return contract.Fail("invalid_graph", "分析结果未通过图结构、对象引用或源码位置校验。")
}

func storageFailure() *contract.Failure {
	return contract.Fail("analysis_failed", "无法暂存或交付分析结果，请检查临时目录和可用空间。")
}

func build(ctx context.Context, path string, requests []contract.Request, timeout time.Duration, out io.Writer) *contract.Failure {
	file, err := os.CreateTemp("", "codegraph-result-*")
	if err != nil {
		return storageFailure()
	}
	defer os.Remove(file.Name())
	defer file.Close()
	var merged *contract.Spool
	if len(requests) > 1 {
		merged, err = contract.NewSpool()
		if err != nil {
			return storageFailure()
		}
		defer merged.Close()
	}
	success := 0
	for i, req := range requests {
		stage := "environment"
		failure := resolveEnvironment(req)
		if failure == nil {
			stage = "analysis"
			if err := file.Truncate(0); err != nil {
				return storageFailure()
			}
			if _, err := file.Seek(0, io.SeekStart); err != nil {
				return storageFailure()
			}
			failure = analyze(ctx, path, req, timeout, file)
		}
		if failure != nil {
			// Only a failed load can be isolated. Once validation or delivery
			// starts, any error invalidates the whole staged result.
			if merged == nil || ctx.Err() != nil || failure.Code != "analysis_failed" {
				return failure
			}
			if err := merged.Issue(&contract.Issue{
				Project: req.Project.Scope(), Stage: stage, Coverage: "none",
				Reason: "missing_context", Message: failure.Message,
			}); err != nil {
				return storageFailure()
			}
			continue
		}
		if err := validateProject(ctx, file, req, merged, i); err != nil {
			return err
		}
		success++
	}
	if success == 0 {
		return contract.Fail("analysis_failed", "所有项目均未产生可信的分析结果。")
	}
	if ctx.Err() != nil {
		return contract.Fail("analysis_failed", "分析已取消。")
	}
	if merged != nil {
		if err := merged.Write(out); err != nil {
			return storageFailure()
		}
	} else {
		// Reuse the validated bytes for a single project.
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return storageFailure()
		}
		if _, err := io.Copy(out, file); err != nil {
			return storageFailure()
		}
	}
	return nil
}

func validateProject(ctx context.Context, file *os.File, req contract.Request, merged *contract.Spool, index int) *contract.Failure {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return storageFailure()
	}
	checker := contract.NewChecker(req.ProjectRoot, req.Files...)
	var sink schema.GraphSink = checker
	if merged != nil {
		sink = &projectSink{checker: checker, merged: merged, prefix: strconv.Itoa(index) + "/"}
	}
	err := schema.ScanGraph(ctx, file, sink)
	if ctx.Err() != nil {
		return contract.Fail("analysis_failed", "分析已取消。")
	}
	if _, ok := err.(*os.PathError); ok {
		return storageFailure()
	}
	if err != nil || checker.Finish() != nil {
		return invalidGraph()
	}
	return nil
}

// Verify all references in each child's own namespace. Disjoint prefixes
// preserve uniqueness and prevent references from crossing projects.
type projectSink struct {
	checker *contract.Checker
	merged  *contract.Spool
	prefix  string
}

func (s *projectSink) Object(id string, o *contract.Object) error {
	if err := s.checker.Object(id, o); err != nil {
		return err
	}
	if o.ParentID != "" {
		o.ParentID = s.prefix + o.ParentID
	}
	return s.merged.Object(s.prefix+id, o)
}

func (s *projectSink) Relation(r *contract.Relation) error {
	if err := s.checker.Relation(r); err != nil {
		return err
	}
	r.SourceID = s.prefix + r.SourceID
	r.TargetID = s.prefix + r.TargetID
	if r.ReceiverID != "" {
		r.ReceiverID = s.prefix + r.ReceiverID
	}
	return s.merged.Relation(r)
}

func (s *projectSink) Issue(i *contract.Issue) error {
	if err := s.checker.Issue(i); err != nil {
		return err
	}
	if i.SourceID != "" {
		i.SourceID = s.prefix + i.SourceID
	}
	return s.merged.Issue(i)
}
