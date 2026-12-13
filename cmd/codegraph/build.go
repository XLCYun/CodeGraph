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

func build(ctx context.Context, tasks []task, timeout time.Duration, out io.Writer) *contract.Failure {
	file, err := os.CreateTemp("", "codegraph-result-*")
	if err != nil {
		return storageFailure()
	}
	defer os.Remove(file.Name())
	defer file.Close()
	// Every output goes through the same diagnostic boundary, even when
	// the graph has only one project and its IDs need no remapping.
	merged, err := contract.NewSpool()
	if err != nil {
		return storageFailure()
	}
	defer merged.Close()
	usable := false
	for i, t := range tasks {
		req, failure := t.req, t.failure
		if failure == nil {
			if err := file.Truncate(0); err != nil {
				return storageFailure()
			}
			if _, err := file.Seek(0, io.SeekStart); err != nil {
				return storageFailure()
			}
			failure = invoke(ctx, t.path, req, timeout, file)
		}
		if failure != nil {
			// Only a failed load can be isolated. Once validation or delivery
			// starts, any error invalidates the whole staged result.
			if len(tasks) == 1 || ctx.Err() != nil || failure.Code != "analysis_failed" {
				return failure
			}
			if err := merged.Issue(&contract.Issue{
				Project: req.Project.Scope(), Stage: t.stage, Coverage: "none",
				Reason: "missing_context", Message: failure.Message,
			}); err != nil {
				return storageFailure()
			}
			continue
		}
		prefix := ""
		if len(tasks) > 1 {
			prefix = strconv.Itoa(i) + "/"
		}
		ok, err := validateProject(ctx, file, req, merged, prefix)
		if err != nil {
			return err
		}
		usable = usable || ok
	}
	if !usable {
		return contract.Fail("analysis_failed", "所有项目均未产生可信的分析结果。")
	}
	if ctx.Err() != nil {
		return contract.Fail("analysis_failed", "分析已取消。")
	}
	if err := merged.Write(out); err != nil {
		return storageFailure()
	}
	return nil
}

func validateProject(ctx context.Context, file *os.File, req contract.Request, merged *contract.Spool, prefix string) (bool, *contract.Failure) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return false, storageFailure()
	}
	checker := contract.NewChecker(req.ProjectRoot, req.Files...)
	sink := &projectSink{checker: checker, merged: merged, prefix: prefix}
	err := schema.ScanGraph(ctx, file, sink)
	if ctx.Err() != nil {
		return false, contract.Fail("analysis_failed", "分析已取消。")
	}
	if _, ok := err.(*os.PathError); ok {
		return false, storageFailure()
	}
	if err != nil || checker.Finish() != nil {
		return false, invalidGraph()
	}
	// A genuinely empty project succeeds. Diagnostics alone do not make
	// an otherwise unavailable project a usable analysis result.
	return sink.hasObjects || !sink.hasIssues, nil
}

// Verify all references in each child's own namespace. Disjoint prefixes
// preserve uniqueness and prevent references from crossing projects.
type projectSink struct {
	checker    *contract.Checker
	merged     *contract.Spool
	prefix     string
	hasObjects bool
	hasIssues  bool
}

func (s *projectSink) Object(id string, o *contract.Object) error {
	if err := s.checker.Object(id, o); err != nil {
		return err
	}
	s.hasObjects = true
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
	s.hasIssues = true
	if i.SourceID != "" {
		i.SourceID = s.prefix + i.SourceID
	}
	i.Message = i.PublicMessage()
	return s.merged.Issue(i)
}
