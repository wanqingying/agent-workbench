package service

import (
	"context"
	"fmt"
	"strings"

	"gocat/internal/memory/logging"
	"gocat/internal/memory/model"
)

// Undo is itself a normal explicit task. Build all compensations before
// submitting a single plan; SubmitPlan checks the versions again under lock.
func (s *Service) Undo(ctx context.Context, request, original, document string) (result error) {
	defer func() {
		logger := logging.FromContext(logging.WithTaskID(ctx, request), "service.undo")
		if result != nil {
			logger.Warn("撤销失败", "event", "undo_failed", "error_kind", ErrorKind(result))
		} else {
			logger.Info("撤销完成", "event", "undo_completed", "original_task_id", original)
		}
	}()
	t, err := s.GetTaskForAgent(ctx, request)
	if err != nil {
		return err
	}
	if t.Kind != "submit" || t.Status != "running" || t.LeaseOwner != WorkerOwner ||
		(!strings.Contains(t.Content, "撤销") && !strings.Contains(t.Content, "回滚") && !strings.Contains(strings.ToLower(t.Content), "undo")) {
		return ErrForbidden
	}
	if t.TargetDocumentID != "" && document != t.TargetDocumentID {
		return ErrForbidden
	}
	var plan model.WritePlan
	if err := s.undoPlan(ctx, t, original, document, &plan); err != nil {
		return err
	}
	return s.SubmitPlan(ctx, request, WorkerOwner, plan)
}

func (s *Service) undoPlan(ctx context.Context, t model.Task, original, document string, plan *model.WritePlan) error {
	o, err := s.GetTaskForAgent(ctx, original)
	if err != nil {
		return err
	}
	manual := t.LeaseOwner == adminOwner && o.SourceClient == adminOwner && o.Kind == "submit"
	if (!manual && (o.Kind != "maintenance" || o.SourceClient != "increment")) || o.Status != "completed" {
		return ErrInvalid
	}
	revs, err := listRevisionsTx(s.store.DB, `SELECT `+revisionCols+` FROM revisions WHERE source_task_id=?`, original)
	if err != nil {
		return err
	}
	plan.Summary = "撤销自动整理 " + original
	if manual {
		plan.Summary = "撤销手动整理 " + original
	}
	for _, r := range revs {
		if document != "" && r.DocumentID != document {
			continue
		}
		d, err := s.GetDocument(ctx, r.DocumentID)
		if err != nil {
			return err
		}
		inactive := manual && (d.Status == "archived" || d.Status == "deleted")
		if d.Version != r.NewVersion || (!inactive && d.Status != "active" && !(d.Status == "pending_review" && d.ID == t.TargetDocumentID)) {
			return fmt.Errorf("%w: %s 已发生变化，无法自动撤销", ErrConflict, d.ID)
		}
		op := model.PlanOperation{DocumentID: d.ID, BaseVersion: &d.Version, Reason: plan.Summary}
		var prev model.ReadResult
		if r.NewVersion > 1 {
			prev, err = s.ReadRevision(ctx, d.ID, r.NewVersion-1, "")
			if err != nil {
				return err
			}
			op.RestoreArchived = manual && prev.Document.Status == "archived"
		}
		if d.Status == "deleted" {
			op.Action = "restore"
		} else if r.NewVersion == 1 || (manual && r.Operation == "restore") {
			op.Action = "soft_delete"
		} else {
			p := prev.Document
			op.Action = "update"
			op.Title = &p.Title
			op.Type = &p.Type
			op.Body = &prev.Body
			op.Summary = &p.Summary
			op.Tags = &p.Tags
			op.Links = &p.Links
			op.Sources = &p.Sources
			op.Visibility = &p.Visibility
			op.Applicability = &p.Applicability
			op.VerifiedAt = &p.VerifiedAt
			op.ValidFrom = &p.ValidFrom
			op.ValidUntil = &p.ValidUntil
		}
		plan.Operations = append(plan.Operations, op)
	}
	if len(plan.Operations) == 0 {
		return ErrNotFound
	}
	return nil
}
