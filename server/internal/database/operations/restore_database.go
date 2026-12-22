package operations

import (
	"fmt"

	"github.com/pgEdge/control-plane/server/internal/database"
	"github.com/pgEdge/control-plane/server/internal/resource"
)

// NodeRestoreResources contains the restore resources for the primary instance
// as well as the end state for both the primary instance and the replica
// instances for the given node.
type NodeRestoreResources struct {
	DatabaseID       string
	DatabaseOwner    string
	DatabaseName     string
	NodeName         string
	PrimaryInstance  *database.InstanceResources
	RestoreInstance  *database.InstanceResources
	ReplicaInstances []*database.InstanceResources
	RestoreConfig    *database.RestoreConfig
}

func (n *NodeRestoreResources) ToNodeResources() *NodeResources {
	all := make([]*database.InstanceResources, 0, 1+len(n.ReplicaInstances))
	all = append(all, n.PrimaryInstance)
	all = append(all, n.ReplicaInstances...)

	return &NodeResources{
		DatabaseID:        n.DatabaseID,
		DatabaseOwner:     n.DatabaseOwner,
		DatabaseName:      n.DatabaseName,
		NodeName:          n.NodeName,
		PrimaryInstanceID: n.PrimaryInstance.InstanceID(),
		InstanceResources: all,
		RestoreConfig:     n.RestoreConfig,
	}
}

func (n *NodeRestoreResources) nodeResourceState() (*resource.State, error) {
	instanceIDs := []string{n.PrimaryInstance.InstanceID()}
	state := resource.NewState()

	for _, instance := range n.ReplicaInstances {
		instanceIDs = append(instanceIDs, instance.InstanceID())
	}

	err := state.AddResource(&database.NodeResource{
		Name:        n.NodeName,
		InstanceIDs: instanceIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to add node resources to state: %w", err)
	}

	return state, nil
}

func (n *NodeRestoreResources) pendingRestore() *database.PendingRestoreResource {
	pending := &database.PendingRestoreResource{NodeName: n.NodeName}
	if n.RestoreConfig != nil {
		pending.SourceDatabaseName = n.RestoreConfig.SourceDatabaseName
	}
	return pending
}

// RestoreNode returns a sequence of states that restore the given node. Unlike
// some of the other functions in this package, these states are not diffs, and
// each state should be merged onto the same base state. This is necessary to
// facilitate deletes during the process, such as deleting the node and instance
// resources before running the restore. See RestoreDatabase for how these
// states are used.
func RestoreNode(node *NodeRestoreResources) ([]*resource.State, error) {
	states := make([]*resource.State, 0, 4)

	// The pre-restore state only contains the orchestrator resources.
	preRestoreState := resource.NewState()
	preRestoreState.Add(node.PrimaryInstance.InstanceDependencies...)
	states = append(states, preRestoreState)

	// The restore state has the restore resources, the instance and the
	// instance monitor.
	restoreState, err := node.RestoreInstance.InstanceState()
	if err != nil {
		return nil, fmt.Errorf("failed to compute state for restore resources: %w", err)
	}
	// The marker has no dependencies, so it's created before the data copy
	// and stays if any later step fails, including the scale up.
	err = restoreState.AddResource(node.pendingRestore())
	if err != nil {
		return nil, fmt.Errorf("failed to add pending restore resource to state: %w", err)
	}
	states = append(states, restoreState)

	postRestore, err := node.PrimaryInstance.InstanceState()
	if err != nil {
		return nil, fmt.Errorf("failed to compute post-restore state for primary instance: %w", err)
	}
	states = append(states, postRestore)

	for _, inst := range node.ReplicaInstances {
		replica, err := inst.InstanceState()
		if err != nil {
			return nil, fmt.Errorf("failed to compute post-restore state for replica instance: %w", err)
		}
		postRestore.Merge(replica)
	}

	nodeState, err := node.nodeResourceState()
	if err != nil {
		return nil, err
	}
	// The end state deletes the marker, after the database resource finishes
	// the restore.
	err = nodeState.AddResource(node.pendingRestore())
	if err != nil {
		return nil, fmt.Errorf("failed to add pending restore resource to state: %w", err)
	}
	states[len(states)-1].Merge(nodeState)

	return states, nil
}

// RestoreDatabase returns a sequence of plans that will restore a database
// using the restore resources for each target node. Note that the `nodes`
// argument should only contain nodes that are _not_ being restored, and
// `targets` should only contain nodes that _are_ being restored. In other
// words, they should be disjoint with each other.
func RestoreDatabase(
	start *resource.State,
	nodes []*NodeResources,
	targets []*NodeRestoreResources,
) ([]resource.Plan, error) {
	// A node that isn't being restored can still have a restore that didn't
	// finish.
	for _, n := range nodes {
		if err := resumePendingRestore(start, n); err != nil {
			return nil, err
		}
	}

	// The other states will be applied on top of this base state.
	base, err := EndState(nodes, nil)
	if err != nil {
		return nil, err
	}

	allNodes := make([]*NodeResources, 0, len(nodes)+len(targets))
	allNodes = append(allNodes, nodes...)

	all := make([][]*resource.State, len(targets))
	for i, target := range targets {
		allNodes = append(allNodes, target.ToNodeResources())

		states, err := RestoreNode(target)
		if err != nil {
			return nil, err
		}
		all[i] = states
	}

	states := mergePartialStates(all)
	for i, state := range states {
		merged := base.Clone()
		merged.Merge(state)

		states[i] = merged
	}

	end, err := EndState(allNodes, nil)
	if err != nil {
		return nil, err
	}
	states = append(states, end)

	plans, err := start.PlanAll(resource.PlanOptions{}, states...)
	if err != nil {
		return nil, fmt.Errorf("failed to generate plans: %w", err)
	}

	return plans, nil
}
