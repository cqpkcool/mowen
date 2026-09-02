package impl

import (
	"database/sql"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// mapReviewCycle studio_review_cycles 行 → 实体（已无 studios 列，直接按 worker_id 归属）。
func mapReviewCycle(rows *sql.Rows) (*services.ReviewCycle, error) {
	m, err := scanRow(rows)
	if err != nil {
		return nil, err
	}
	c := &services.ReviewCycle{}
	c.ID = str(m, "id")
	c.TaskID = str(m, "task_id")
	c.SessionID = str(m, "session_id")
	c.WorkerID = str(m, "worker_id")
	c.CycleNo = intv(m, "cycle_no")
	c.Status = str(m, "status")
	c.Round = intv(m, "round")
	c.ReviewerIdx = intv(m, "reviewer_idx")
	c.ReviewerRound = intv(m, "reviewer_round")
	c.CreatedAt = int64v(m, "created_at")
	c.FinishedAt = int64v(m, "finished_at")
	c.UpdatedAt = int64v(m, "updated_at")
	return c, nil
}

// mapReviewVerdict studio_review_verdicts 行 → 实体。
func mapReviewVerdict(rows *sql.Rows) (*services.ReviewVerdict, error) {
	m, err := scanRow(rows)
	if err != nil {
		return nil, err
	}
	v := &services.ReviewVerdict{}
	v.ID = str(m, "id")
	v.CycleID = str(m, "cycle_id")
	v.PersonaID = str(m, "persona_id")
	v.PersonaName = str(m, "persona_name")
	v.Verdict = str(m, "verdict")
	v.FindingsJSON = str(m, "findings_json")
	if v.FindingsJSON == "" {
		v.FindingsJSON = "[]"
	}
	v.OpinionText = str(m, "opinion_text")
	v.Round = intv(m, "round")
	v.CreatedAt = int64v(m, "created_at")
	return v, nil
}

// mapReviewArtifact studio_review_artifacts 行 → 实体。
func mapReviewArtifact(rows *sql.Rows) (*services.ReviewArtifact, error) {
	m, err := scanRow(rows)
	if err != nil {
		return nil, err
	}
	a := &services.ReviewArtifact{}
	a.ID = str(m, "id")
	a.CycleID = str(m, "cycle_id")
	a.PersonaID = str(m, "persona_id")
	a.ArtifactPath = str(m, "artifact_path")
	a.ChangeKind = str(m, "change_kind")
	a.Fingerprint = str(m, "fingerprint")
	a.CreatedAt = int64v(m, "created_at")
	return a, nil
}
