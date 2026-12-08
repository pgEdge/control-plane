package activities

import (
	"context"
	"fmt"

	"github.com/cschleiden/go-workflows/activity"
	"github.com/cschleiden/go-workflows/workflow"

	"github.com/pgEdge/control-plane/server/internal/database"
	"github.com/pgEdge/control-plane/server/internal/utils"
)

type GetInstanceResourcesInput struct {
	Spec    *database.InstanceSpec
	Scripts database.Scripts
}

type GetInstanceResourcesOutput struct {
	Resources *database.InstanceResources
}

func (a *Activities) ExecuteGetInstanceResources(
	ctx workflow.Context,
	input *GetInstanceResourcesInput,
) workflow.Future[*GetInstanceResourcesOutput] {
	options := workflow.ActivityOptions{
		Queue: utils.HostQueue(input.Spec.HostID),
		RetryOptions: workflow.RetryOptions{
			MaxAttempts: 1,
		},
	}
	return workflow.ExecuteActivity[*GetInstanceResourcesOutput](ctx, options, a.GetInstanceResources, input)
}

func (a *Activities) GetInstanceResources(ctx context.Context, input *GetInstanceResourcesInput) (*GetInstanceResourcesOutput, error) {
	logger := activity.Logger(ctx).With(
		"database_id", input.Spec.DatabaseID,
		"instance_id", input.Spec.InstanceID,
	)
	logger.Info("getting instance resources")

	spec, err := a.DatabaseService.ReconcileInstanceSpec(ctx, input.Spec)
	if err != nil {
		return nil, fmt.Errorf("failed to reconcile instance spec: %w", err)
	}

	resources, err := a.Orchestrator.GenerateInstanceResources(ctx, spec, input.Scripts)
	if err != nil {
		return nil, fmt.Errorf("failed to generate instance resources: %w", err)
	}

	return &GetInstanceResourcesOutput{
		Resources: resources,
	}, nil
}
