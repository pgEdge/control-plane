package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/rs/zerolog"

	"github.com/pgEdge/control-plane/server/internal/certificates"
	"github.com/pgEdge/control-plane/server/internal/cluster"
	"github.com/pgEdge/control-plane/server/internal/database"
	"github.com/pgEdge/control-plane/server/internal/host"
	"github.com/pgEdge/control-plane/server/internal/pgbackrest"
	"github.com/pgEdge/control-plane/server/internal/workflows"
)

type WorkflowExecutor interface {
	Execute(ctx context.Context, workflowName string, args map[string]interface{}) error
}

type DefaultWorkflowExecutor struct {
	logger      zerolog.Logger
	workflowSvc *workflows.Service
	dbSvc       *database.Service
	caRotation  caRotationDeps
}

func NewDefaultWorkflowExecutor(
	logger zerolog.Logger,
	wf *workflows.Service,
	dbSvc *database.Service,
	certSvc *certificates.Service,
	hostSvc *host.Service,
	clusterSvc *cluster.Service,
) *DefaultWorkflowExecutor {
	return &DefaultWorkflowExecutor{
		logger:      logger,
		workflowSvc: wf,
		dbSvc:       dbSvc,
		caRotation: caRotationDeps{
			certs:     certSvc,
			hosts:     hostSvc,
			databases: dbSvc,
			clusters:  clusterSvc,
			workflows: wf,
		},
	}
}

func (e *DefaultWorkflowExecutor) Execute(ctx context.Context, workflowName string, args map[string]interface{}) error {
	switch workflowName {
	case WorkflowCreatePgBackRestBackup:
		var input CreatePgBackRestBackupScheduleInput
		if err := decodeArgs(args, &input); err != nil {
			return err
		}

		db, err := e.dbSvc.GetDatabase(ctx, input.DatabaseID)
		if err != nil {
			return fmt.Errorf("failed to fetch database: %w", err)
		}
		if !database.DatabaseStateModifiable(db.State) {
			return fmt.Errorf("database is not in a modifiable state: %s", db.State)
		}

		node, err := db.Spec.Node(input.NodeName)
		if err != nil {
			return fmt.Errorf("invalid node name '%s': %w", input.NodeName, err)
		}

		instances := []*workflows.InstanceHost{}
		for _, hostID := range node.HostIDs {
			instances = append(instances, &workflows.InstanceHost{
				InstanceID: database.InstanceIDFor(hostID, input.DatabaseID, input.NodeName),
				HostID:     hostID,
			})
		}
		_, err = e.workflowSvc.CreatePgBackRestBackup(ctx,
			input.DatabaseID,
			input.NodeName,
			false,
			instances,
			&pgbackrest.BackupOptions{
				Type: pgbackrest.BackupType(input.Type),
			},
		)
		return err

	case WorkflowRotateCA:
		return rotateCAIfNeeded(ctx, e.logger, e.caRotation, time.Now())

	default:
		return fmt.Errorf("unknown workflow: %s", workflowName)
	}
}

func decodeArgs(args map[string]interface{}, out interface{}) error {
	res, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("failed to marshal args: %w", err)
	}
	if err := json.Unmarshal(res, out); err != nil {
		return fmt.Errorf("failed to unmarshal args into %T: %w", out, err)
	}
	return nil
}

// Schedule input struct matching scheduled job args
type CreatePgBackRestBackupScheduleInput struct {
	DatabaseID string `json:"database_id"`
	NodeName   string `json:"node_name"`
	Type       string `json:"type"`
}
