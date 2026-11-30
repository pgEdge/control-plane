package workflows

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/cschleiden/go-workflows/workflow"

	"github.com/pgEdge/control-plane/server/internal/database"
	"github.com/pgEdge/control-plane/server/internal/host"
	"github.com/pgEdge/control-plane/server/internal/workflows/activities"
)

type ValidateSpecInput struct {
	DatabaseID   string
	Spec         *database.Spec
	PreviousSpec *database.Spec
}

type ValidateSpecOutput struct {
	Valid  bool     `json:"valid"`
	Errors []string `json:"errors,omitempty"`
}

func (o *ValidateSpecOutput) merge(results []*database.ValidationResult) {
	for _, r := range results {
		if r.Valid {
			continue
		}
		o.Valid = false
		for _, err := range r.Errors {
			msg := fmt.Sprintf("validation error for node %s, host %s: %s", r.NodeName, r.HostID, err)
			if r.NodeName == "" {
				msg = fmt.Sprintf("validation error for host %s: %s", r.HostID, err)
			}
			o.Errors = append(o.Errors, msg)
		}
	}
}

func (w *Workflows) ValidateSpec(ctx workflow.Context, input *ValidateSpecInput) (*ValidateSpecOutput, error) {
	databaseID := input.DatabaseID

	logger := workflow.Logger(ctx).With("database_id", databaseID)
	logger.Info("starting database spec validation")

	instancesByHost, err := w.getInstancesByHost(ctx, input.Spec, input.PreviousSpec)
	if err != nil {
		logger.Error("failed to get instances by host", "error", err)
		return nil, fmt.Errorf("failed to get instances by host: %w", err)
	}

	var futures []workflow.Future[*activities.ValidateInstanceSpecsOutput]
	var futureHostIDs []string
	// Sorted so that errors are reported in a consistent order.
	for _, hostID := range slices.Sorted(maps.Keys(instancesByHost)) {
		grp := instancesByHost[hostID]
		if len(grp.Current) == 0 && len(grp.Services) == 0 {
			continue
		}
		input := &activities.ValidateInstanceSpecsInput{
			DatabaseID:    databaseID,
			Specs:         grp.Current,
			PreviousSpecs: grp.Previous,
			Services:      grp.Services,
		}

		future := w.Activities.ExecuteValidateInstanceSpecs(ctx, hostID, input)
		futures = append(futures, future)
		futureHostIDs = append(futureHostIDs, hostID)
	}

	overallResult := &ValidateSpecOutput{Valid: true}

	var allErrors []error
	var serviceVersions []hostServiceVersions
	for i, instanceFuture := range futures {
		output, err := instanceFuture.Get(ctx)
		if err != nil {
			allErrors = append(allErrors, err)
			continue
		}
		overallResult.merge(output.Results)
		if len(output.ServiceVersions) > 0 {
			serviceVersions = append(serviceVersions, hostServiceVersions{
				hostID:   futureHostIDs[i],
				versions: output.ServiceVersions,
			})
		}
	}

	if err := errors.Join(allErrors...); err != nil {
		logger.Error("failed to validate instances", "error", err)
		return nil, fmt.Errorf("failed to validate instances: %w", err)
	}

	if errs := latestServiceVersionErrors(input.Spec.Services, serviceVersions); len(errs) > 0 {
		overallResult.Valid = false
		overallResult.Errors = append(overallResult.Errors, errs...)
	}

	logger.Info("instance validation succeeded")
	return overallResult, nil
}

type hostServiceVersions struct {
	hostID   string
	versions map[string]string
}

// latestServiceVersionErrors returns an error for each service that uses
// "latest" and would run different versions on different hosts. Each host
// resolves "latest" to the version that's installed on it, so the hosts must
// agree for every instance to run the same version.
func latestServiceVersionErrors(services []*database.ServiceSpec, hosts []hostServiceVersions) []string {
	var errs []string
	for _, svc := range services {
		if svc.Version != host.ServiceVersionLatest {
			continue
		}
		var found []string
		distinct := map[string]bool{}
		for _, h := range hosts {
			if version, ok := h.versions[svc.ServiceID]; ok {
				found = append(found, fmt.Sprintf("%s has %s", h.hostID, version))
				distinct[version] = true
			}
		}
		if len(distinct) > 1 {
			errs = append(errs, fmt.Sprintf(
				"service %q: hosts have different versions of %s installed (%s). install the same version on every host or request a specific version",
				svc.ServiceID, svc.ServiceType, strings.Join(found, ", "),
			))
		}
	}
	return errs
}

type hostGroup struct {
	Current  []*database.InstanceSpec
	Previous []*database.InstanceSpec
	Services []*database.ServiceSpec
}

func (w *Workflows) getInstancesByHost(
	ctx workflow.Context,
	spec *database.Spec,
	prev *database.Spec,
) (map[string]hostGroup, error) {

	curNodes, err := spec.NodeInstances()
	if err != nil {
		return nil, fmt.Errorf("failed to get node instances (current): %w", err)
	}
	curByHost := indexInstancesByHost(curNodes)

	var prevByHost map[string][]*database.InstanceSpec
	if prev != nil {
		prevNodes, perr := prev.NodeInstances()
		if perr != nil {
			return nil, fmt.Errorf("failed to get node instances (previous): %w", perr)
		}
		prevByHost = indexInstancesByHost(prevNodes)
	} else {
		prevByHost = make(map[string][]*database.InstanceSpec, 0)
	}

	res := make(map[string]hostGroup, len(curByHost))
	for hostID, curr := range curByHost {
		res[hostID] = hostGroup{
			Current:  curr,
			Previous: prevByHost[hostID],
		}
	}
	// Services can run on hosts that don't run any database instances, so
	// those hosts need to validate their services too.
	for _, svc := range spec.Services {
		for _, hostID := range svc.HostIDs {
			grp := res[hostID]
			grp.Services = append(grp.Services, svc)
			res[hostID] = grp
		}
	}

	return res, nil
}

func indexInstancesByHost(nodes []*database.NodeInstances) map[string][]*database.InstanceSpec {
	mp := make(map[string][]*database.InstanceSpec, len(nodes))
	for _, n := range nodes {
		for _, inst := range n.Instances {
			if inst == nil || inst.HostID == "" {
				continue
			}
			mp[inst.HostID] = append(mp[inst.HostID], inst)
		}
	}
	return mp
}
