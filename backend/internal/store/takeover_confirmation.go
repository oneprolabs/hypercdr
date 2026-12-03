package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

var ErrTakeoverNotConfirmable = errors.New("only a successful takeover restore can be confirmed")

type TakeoverConfirmation struct {
	TaskID         string    `json:"taskId"`
	ConfirmedBy    string    `json:"confirmedBy"`
	ConfirmedLogin string    `json:"confirmedLogin,omitempty"`
	ConfirmedAt    time.Time `json:"confirmedAt"`
}

type TakeoverStep struct {
	Step           string    `json:"step"`
	ConfirmedBy    string    `json:"confirmedBy"`
	ConfirmedLogin string    `json:"confirmedLogin,omitempty"`
	ConfirmedAt    time.Time `json:"confirmedAt"`
}

var takeoverSteps = []string{"business_validation", "traffic_switch", "source_isolation"}

func (s *PostgresStore) GetTakeoverSteps(taskID, tenantID string) ([]TakeoverStep, error) {
	rows, err := s.db.Query(`select step,confirmed_by,confirmed_at from takeover_handover_steps where task_id=$1 and tenant_id=$2 order by case step when 'business_validation' then 1 when 'traffic_switch' then 2 else 3 end`, taskID, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	steps := []TakeoverStep{}
	for rows.Next() {
		var step TakeoverStep
		if err := rows.Scan(&step.Step, &step.ConfirmedBy, &step.ConfirmedAt); err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	return steps, rows.Err()
}

func (s *PostgresStore) ConfirmTakeoverStep(taskID, tenantID, actorID, step string) (TakeoverStep, error) {
	position := -1
	for index, value := range takeoverSteps {
		if value == step {
			position = index
		}
	}
	if position < 0 {
		return TakeoverStep{}, ErrTakeoverNotConfirmable
	}
	tx, err := s.beginTakeoverConfirmation(taskID, tenantID, actorID)
	if err != nil {
		return TakeoverStep{}, err
	}
	defer tx.Rollback()
	var result TakeoverStep
	err = tx.QueryRow(`select step,confirmed_by,confirmed_at from takeover_handover_steps where task_id=$1 and tenant_id=$2 and step=$3`, taskID, tenantID, step).Scan(&result.Step, &result.ConfirmedBy, &result.ConfirmedAt)
	if err == nil {
		return result, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	var confirmed bool
	if err := tx.QueryRow(`select exists(select 1 from takeover_confirmations where task_id=$1 and tenant_id=$2)`, taskID, tenantID).Scan(&confirmed); err != nil {
		return result, err
	}
	if confirmed {
		return result, ErrTakeoverNotConfirmable
	}
	if position > 0 {
		var previous bool
		if err := tx.QueryRow(`select exists(select 1 from takeover_handover_steps where task_id=$1 and tenant_id=$2 and step=$3)`, taskID, tenantID, takeoverSteps[position-1]).Scan(&previous); err != nil {
			return result, err
		}
		if !previous {
			return result, ErrTakeoverNotConfirmable
		}
	}
	err = tx.QueryRow(`insert into takeover_handover_steps(task_id,tenant_id,step,confirmed_by) values($1,$2,$3,$4) returning step,confirmed_by,confirmed_at`, taskID, tenantID, step, actorID).Scan(&result.Step, &result.ConfirmedBy, &result.ConfirmedAt)
	if err != nil {
		return result, err
	}
	return result, tx.Commit()
}

func (s *PostgresStore) GetTakeoverConfirmation(taskID, tenantID string) (TakeoverConfirmation, bool, error) {
	var confirmation TakeoverConfirmation
	err := s.db.QueryRow(`select task_id::text,confirmed_by,confirmed_at from takeover_confirmations where task_id=$1 and tenant_id=$2`, taskID, tenantID).Scan(&confirmation.TaskID, &confirmation.ConfirmedBy, &confirmation.ConfirmedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return confirmation, false, nil
	}
	return confirmation, err == nil, err
}

func (s *PostgresStore) ConfirmTakeover(taskID, tenantID, actorID string) (TakeoverConfirmation, error) {
	tx, err := s.beginTakeoverConfirmation(taskID, tenantID, actorID)
	if err != nil {
		return TakeoverConfirmation{}, err
	}
	defer tx.Rollback()
	var confirmation TakeoverConfirmation
	err = tx.QueryRow(`select task_id::text,confirmed_by,confirmed_at from takeover_confirmations where task_id=$1 and tenant_id=$2`, taskID, tenantID).Scan(&confirmation.TaskID, &confirmation.ConfirmedBy, &confirmation.ConfirmedAt)
	if err == nil {
		return confirmation, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return confirmation, err
	}
	var count int
	if err := tx.QueryRow(`select count(*) from takeover_handover_steps where task_id=$1 and tenant_id=$2`, taskID, tenantID).Scan(&count); err != nil {
		return confirmation, err
	}
	if count != len(takeoverSteps) {
		return confirmation, ErrTakeoverNotConfirmable
	}
	if err := tx.QueryRow(`insert into takeover_confirmations(task_id,tenant_id,confirmed_by) values($1,$2,$3) returning task_id::text,confirmed_by,confirmed_at`, taskID, tenantID, actorID).Scan(&confirmation.TaskID, &confirmation.ConfirmedBy, &confirmation.ConfirmedAt); err != nil {
		return confirmation, err
	}
	return confirmation, tx.Commit()
}

func (s *PostgresStore) beginTakeoverConfirmation(taskID, tenantID, actorID string) (*sql.Tx, error) {
	if strings.TrimSpace(actorID) == "" {
		return nil, ErrTakeoverNotConfirmable
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	ready := false
	defer func() {
		if !ready {
			_ = tx.Rollback()
		}
	}()
	var clusterID string
	if err := tx.QueryRow(`select coalesce(cluster_id::text,'') from tasks where id=$1 and tenant_id=$2`, taskID, tenantID).Scan(&clusterID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTakeoverNotConfirmable
		}
		return nil, err
	}
	if clusterID != "" {
		if _, err := tx.Exec(`select pg_advisory_xact_lock(hashtextextended($1,0))`, "drill-cleanup:"+clusterID); err != nil {
			return nil, err
		}
	}
	var kind, status string
	err = tx.QueryRow(`select type,status from tasks where id=$1 and tenant_id=$2 for update`, taskID, tenantID).Scan(&kind, &status)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (kind != "takeover" || status != "succeeded")) {
		return nil, ErrTakeoverNotConfirmable
	}
	if err != nil {
		return nil, err
	}
	var retiring bool
	if err := tx.QueryRow(`select exists(select 1 from tasks where tenant_id=$1 and type='protection-cleanup' and payload->>'cleanupMode'='takeover' and payload->>'recoveryTaskId'=$2)`, tenantID, taskID).Scan(&retiring); err != nil {
		return nil, err
	}
	if retiring {
		return nil, ErrTakeoverNotConfirmable
	}
	ready = true
	return tx, nil
}
