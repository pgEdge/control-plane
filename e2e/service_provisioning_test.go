//go:build e2e_test

package e2e

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	controlplane "github.com/pgEdge/control-plane/api/apiv1/gen/control_plane"
	"github.com/pgEdge/control-plane/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestProvisionMCPService tests provisioning an MCP server service with a database.
func TestProvisionMCPService(t *testing.T) {
	t.Parallel()

	fixture.SkipIfServicePackagesNotInstalled(t)

	host1 := fixture.HostIDs()[0]

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	t.Log("Creating database with MCP service")

	// Create database with MCP service in spec
	db := fixture.NewDatabaseFixture(ctx, t, &controlplane.CreateDatabaseRequest{
		Spec: &controlplane.DatabaseSpec{
			DatabaseName: "test_mcp_service",
			DatabaseUsers: []*controlplane.DatabaseUserSpec{
				{
					Username:   "admin",
					Password:   pointerTo("testpassword"),
					DbOwner:    pointerTo(true),
					Attributes: []string{"LOGIN", "SUPERUSER"},
				},
			},
			Port:        pointerTo(0),
			PatroniPort: pointerTo(0),
			Nodes: []*controlplane.DatabaseNodeSpec{
				{
					Name:    "n1",
					HostIds: []controlplane.Identifier{controlplane.Identifier(host1)},
				},
			},
			Services: []*controlplane.ServiceSpec{
				{
					ServiceID:   "mcp-server",
					ServiceType: "mcp",
					ConnectAs:   "admin",
					//Version:     "1.0.0",
					Version: "latest",
					HostIds: []controlplane.Identifier{controlplane.Identifier(host1)},
					Port:    pointerTo(0),
					Config: map[string]any{
						"llm_enabled":       true,
						"llm_provider":      "anthropic",
						"llm_model":         "claude-sonnet-5-5",
						"anthropic_api_key": "sk-ant-test-key-12345",
					},
				},
			},
		},
	})

	t.Log("Database created, verifying service instances")

	// Verify service instances exist
	require.NotNil(t, db.ServiceInstances, "ServiceInstances should not be nil")
	require.Len(t, db.ServiceInstances, 1, "Expected 1 service instance")

	serviceInstance := db.ServiceInstances[0]

	// Verify service instance properties
	assert.Equal(t, "mcp-server", serviceInstance.ServiceID, "Service ID should match")
	assert.Equal(t, string(host1), serviceInstance.HostID, "Host ID should match")
	assert.NotEmpty(t, serviceInstance.ServiceInstanceID, "Service instance ID should not be empty")

	// Verify service instance state
	// Note: State might be "creating" or "running" depending on timing
	validStates := []string{"creating", "running"}
	assert.Contains(t, validStates, serviceInstance.State, "Service instance should be in a valid state")

	t.Logf("Service instance created: %s (state: %s)", serviceInstance.ServiceInstanceID, serviceInstance.State)

	// Wait for service to be running if it's still creating
	if serviceInstance.State == "creating" {
		t.Log("Service is still creating, waiting for it to become running...")

		maxWait := 5 * time.Minute
		pollInterval := 5 * time.Second
		deadline := time.Now().Add(maxWait)

		for time.Now().Before(deadline) {
			err := db.Refresh(ctx)
			require.NoError(t, err, "Failed to refresh database")

			if len(db.ServiceInstances) > 0 && db.ServiceInstances[0].State == "running" {
				t.Log("Service is now running")
				break
			}

			time.Sleep(pollInterval)
		}

		// Verify final state
		require.Len(t, db.ServiceInstances, 1, "Service instance should still exist")
		assert.Equal(t, "running", db.ServiceInstances[0].State, "Service should be running after wait")
	}

	// Verify service instance status/connection info exists
	serviceInstance = db.ServiceInstances[0]
	if serviceInstance.Status != nil {
		t.Log("Verifying service instance connection info")

		// Verify basic connection info exists
		assert.NotEmpty(t, serviceInstance.Status.Addresses, "Addresses should be set")
		t.Logf("Service addresses: %s", strings.Join(serviceInstance.Status.Addresses, ", "))

		// Verify ports are configured
		if len(serviceInstance.Status.Ports) > 0 {
			t.Logf("Service has %d ports configured", len(serviceInstance.Status.Ports))
			for _, port := range serviceInstance.Status.Ports {
				t.Logf("  - %s: container_port=%v", port.Name, port.ContainerPort)
			}

			// Verify the HTTP port is exposed. Swarm reports the published
			// container port 8080 under its protocol name, while systemd
			// reports an "http" port on the allocated port.
			foundHTTPPort := false
			for _, port := range serviceInstance.Status.Ports {
				if port.ContainerPort == nil {
					continue
				}
				if fixture.Orchestrator() == "systemd" {
					foundHTTPPort = port.Name == "http"
				} else {
					foundHTTPPort = *port.ContainerPort == 8080
				}
				if foundHTTPPort {
					break
				}
			}
			assert.True(t, foundHTTPPort, "HTTP port should be configured")
		}
	} else {
		t.Log("Service instance status not yet populated (this may be expected if container is still starting)")
	}

	t.Log("MCP service provisioning test completed successfully")
}

// TestProvisionMultiHostMCPService tests provisioning MCP service on multiple hosts.
func TestProvisionMultiHostMCPService(t *testing.T) {
	t.Parallel()

	fixture.SkipIfServicePackagesNotInstalled(t)

	host1 := fixture.HostIDs()[0]
	host2 := fixture.HostIDs()[1]
	host3 := fixture.HostIDs()[2]

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	t.Log("Creating database with MCP service on multiple hosts")

	// Create database with MCP service on 3 hosts
	db := fixture.NewDatabaseFixture(ctx, t, &controlplane.CreateDatabaseRequest{
		Spec: &controlplane.DatabaseSpec{
			DatabaseName: "test_mcp_multihost",
			DatabaseUsers: []*controlplane.DatabaseUserSpec{
				{
					Username:   "admin",
					Password:   pointerTo("testpassword"),
					DbOwner:    pointerTo(true),
					Attributes: []string{"LOGIN", "SUPERUSER"},
				},
			},
			Port:        pointerTo(0),
			PatroniPort: pointerTo(0),
			Nodes: []*controlplane.DatabaseNodeSpec{
				{
					Name:    "n1",
					HostIds: []controlplane.Identifier{controlplane.Identifier(host1)},
				},
			},
			Services: []*controlplane.ServiceSpec{
				{
					ServiceID:   "mcp-server",
					ServiceType: "mcp",
					ConnectAs:   "admin",
					//Version:     "1.0.0",
					Version: "latest",
					HostIds: []controlplane.Identifier{
						controlplane.Identifier(host1),
						controlplane.Identifier(host2),
						controlplane.Identifier(host3),
					},
					Port: pointerTo(0),
					Config: map[string]any{
						"llm_enabled":    true,
						"llm_provider":   "openai",
						"llm_model":      "gpt-4",
						"openai_api_key": "sk-test-key-67890",
					},
				},
			},
		},
	})

	t.Log("Database created, verifying service instances on all hosts")

	// Verify service instances exist for all hosts
	require.NotNil(t, db.ServiceInstances, "ServiceInstances should not be nil")
	require.Len(t, db.ServiceInstances, 3, "Expected 3 service instances (one per host)")

	// Track which hosts have service instances
	hostsWithServices := make(map[string]bool)
	for _, si := range db.ServiceInstances {
		hostsWithServices[si.HostID] = true

		// Verify basic properties
		assert.Equal(t, "mcp-server", si.ServiceID, "Service ID should match")
		assert.NotEmpty(t, si.ServiceInstanceID, "Service instance ID should not be empty")

		t.Logf("Service instance on host %s: %s (state: %s)", si.HostID, si.ServiceInstanceID, si.State)
	}

	// Verify all three hosts have service instances
	assert.True(t, hostsWithServices[host1], "Host 1 should have a service instance")
	assert.True(t, hostsWithServices[host2], "Host 2 should have a service instance")
	assert.True(t, hostsWithServices[host3], "Host 3 should have a service instance")

	t.Log("Multi-host MCP service provisioning test completed successfully")
}

// TestUpdateDatabaseService verifies that services can be declaratively
// added to and removed from an existing database via update, sharing a
// single database across subtests since the update behavior (not the
// database creation) is under test. Add runs before Remove since Remove
// depends on a service already being present.
func TestUpdateDatabaseService(t *testing.T) {
	t.Parallel()

	fixture.SkipIfServicePackagesNotInstalled(t)

	host1 := fixture.HostIDs()[0]
	host2 := fixture.HostIDs()[1]

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	t.Log("Creating database without services")

	// Create database without services
	db := fixture.NewDatabaseFixture(ctx, t, &controlplane.CreateDatabaseRequest{
		Spec: &controlplane.DatabaseSpec{
			DatabaseName: "test_update_database_service",
			DatabaseUsers: []*controlplane.DatabaseUserSpec{
				{
					Username:   "admin",
					Password:   pointerTo("testpassword"),
					DbOwner:    pointerTo(true),
					Attributes: []string{"LOGIN", "SUPERUSER"},
				},
			},
			Port:        pointerTo(0),
			PatroniPort: pointerTo(0),
			Nodes: []*controlplane.DatabaseNodeSpec{
				{
					Name:    "n1",
					HostIds: []controlplane.Identifier{controlplane.Identifier(host1)},
				},
			},
		},
	})

	// Verify no service instances initially
	assert.Empty(t, db.ServiceInstances, "Should have no service instances initially")

	addOK := t.Run("Add", func(t *testing.T) {
		t.Log("Adding MCP service to existing database")

		// Update database to add service
		err := db.Update(ctx, UpdateOptions{
			Spec: &controlplane.DatabaseSpec{
				DatabaseName: "test_update_database_service",
				DatabaseUsers: []*controlplane.DatabaseUserSpec{
					{
						Username:   "admin",
						Password:   pointerTo("testpassword"),
						DbOwner:    pointerTo(true),
						Attributes: []string{"LOGIN", "SUPERUSER"},
					},
				},
				Port:        pointerTo(0),
				PatroniPort: pointerTo(0),
				Nodes: []*controlplane.DatabaseNodeSpec{
					{
						Name:    "n1",
						HostIds: []controlplane.Identifier{controlplane.Identifier(host1)},
					},
				},
				Services: []*controlplane.ServiceSpec{
					{
						ServiceID:   "mcp-server",
						ServiceType: "mcp",
						ConnectAs:   "admin",
						//Version:     "1.0.0",
						Version: "latest",
						HostIds: []controlplane.Identifier{controlplane.Identifier(host2)},
						Port:    pointerTo(0),
						Config: map[string]any{
							"llm_enabled":  true,
							"llm_provider": "ollama",
							"llm_model":    "llama2",
							"ollama_url":   "http://localhost:11434",
						},
					},
				},
			},
		})
		require.NoError(t, err, "Failed to update database")

		t.Log("Database updated, verifying service instance was added")

		// Verify service instance was created
		require.NotNil(t, db.ServiceInstances, "ServiceInstances should not be nil")
		require.Len(t, db.ServiceInstances, 1, "Expected 1 service instance after update")

		serviceInstance := db.ServiceInstances[0]
		assert.Equal(t, "mcp-server", serviceInstance.ServiceID, "Service ID should match")
		assert.Equal(t, string(host2), serviceInstance.HostID, "Host ID should match")

		t.Logf("Service instance added: %s (state: %s)", serviceInstance.ServiceInstanceID, serviceInstance.State)

		t.Log("Add service to existing database test completed successfully")
	})
	if !addOK {
		t.Fatal("Add subtest failed; skipping Remove since it depends on the service being present")
	}

	t.Run("Remove", func(t *testing.T) {
		t.Log("Removing service from database")

		// Update database to remove service (empty services array)
		err := db.Update(ctx, UpdateOptions{
			Spec: &controlplane.DatabaseSpec{
				DatabaseName: "test_update_database_service",
				DatabaseUsers: []*controlplane.DatabaseUserSpec{
					{
						Username:   "admin",
						Password:   pointerTo("testpassword"),
						DbOwner:    pointerTo(true),
						Attributes: []string{"LOGIN", "SUPERUSER"},
					},
				},
				Port:        pointerTo(0),
				PatroniPort: pointerTo(0),
				Nodes: []*controlplane.DatabaseNodeSpec{
					{
						Name:    "n1",
						HostIds: []controlplane.Identifier{controlplane.Identifier(host1)},
					},
				},
				Services: []*controlplane.ServiceSpec{}, // Empty services array
			},
		})
		require.NoError(t, err, "Failed to update database")

		t.Log("Database updated, verifying service instance was removed")

		// Verify service instance was removed (declarative deletion)
		assert.Empty(t, db.ServiceInstances, "Service instances should be empty after removal")

		t.Log("Remove service test completed successfully")
	})
}

// TestProvisionMCPServiceUnsupportedVersion tests that database creation is
// rejected when a service requests a version that its hosts don't support.
// Version "99.99.99" passes the API's semver pattern but isn't supported by any
// host, so the spec is rejected before a workflow starts and no database is
// created.
func TestProvisionMCPServiceUnsupportedVersion(t *testing.T) {
	t.Parallel()

	fixture.SkipIfServicePackagesNotInstalled(t)

	host1 := fixture.HostIDs()[0]

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	t.Log("Creating database with MCP service using unsupported version")

	createResp, err := fixture.Client.CreateDatabase(ctx, &controlplane.CreateDatabaseRequest{
		Spec: &controlplane.DatabaseSpec{
			DatabaseName: "test_mcp_unsupported_ver",
			DatabaseUsers: []*controlplane.DatabaseUserSpec{
				{
					Username:   "admin",
					Password:   pointerTo("testpassword"),
					DbOwner:    pointerTo(true),
					Attributes: []string{"LOGIN", "SUPERUSER"},
				},
			},
			Port:        pointerTo(0),
			PatroniPort: pointerTo(0),
			Nodes: []*controlplane.DatabaseNodeSpec{
				{
					Name:    "n1",
					HostIds: []controlplane.Identifier{controlplane.Identifier(host1)},
				},
			},
			Services: []*controlplane.ServiceSpec{
				{
					ServiceID:   "mcp-server",
					ServiceType: "mcp",
					ConnectAs:   "admin",
					Version:     "99.99.99", // Valid semver but not registered in ServiceVersions
					HostIds:     []controlplane.Identifier{controlplane.Identifier(host1)},
					Port:        pointerTo(0),
					Config: map[string]any{
						"llm_enabled":       true,
						"llm_provider":      "anthropic",
						"llm_model":         "claude-sonnet-5-5",
						"anthropic_api_key": "sk-ant-test-key-12345",
					},
				},
			},
		},
	})
	require.Error(t, err, "CreateDatabase should reject an unsupported service version")
	assert.ErrorIs(t, err, client.ErrInvalidInput, "Error should be invalid input")
	assert.Nil(t, createResp, "CreateDatabase should not return a response")
	assert.Contains(t, err.Error(), "99.99.99", "Error should name the unsupported version")

	t.Logf("CreateDatabase rejected as expected: %s", err)

	t.Log("Unsupported version test completed successfully")
}

// TestProvisionMCPServiceRecovery tests that a database can be corrected after a
// service update with an unsupported version is rejected. The sequence is:
//  1. Create a database without services
//  2. Update it with an unsupported service version (rejected at submit time;
//     the database stays "available" and nothing is applied)
//  3. Update it with a corrected service version
//  4. Verify the database is "available" and the service instance is created and running
func TestProvisionMCPServiceRecovery(t *testing.T) {
	t.Parallel()

	fixture.SkipIfServicePackagesNotInstalled(t)

	host1 := fixture.HostIDs()[0]

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	baseSpec := func(services []*controlplane.ServiceSpec) *controlplane.DatabaseSpec {
		return &controlplane.DatabaseSpec{
			DatabaseName: "test_mcp_recovery",
			DatabaseUsers: []*controlplane.DatabaseUserSpec{
				{
					Username:   "admin",
					Password:   pointerTo("testpassword"),
					DbOwner:    pointerTo(true),
					Attributes: []string{"LOGIN", "SUPERUSER"},
				},
			},
			Port:        pointerTo(0),
			PatroniPort: pointerTo(0),
			Nodes: []*controlplane.DatabaseNodeSpec{
				{
					Name:    "n1",
					HostIds: []controlplane.Identifier{controlplane.Identifier(host1)},
				},
			},
			Services: services,
		}
	}

	// --- Step 1: Create database without services ---

	t.Log("Creating database without services")

	createResp, err := fixture.Client.CreateDatabase(ctx, &controlplane.CreateDatabaseRequest{
		Spec: baseSpec(nil),
	})
	require.NoError(t, err, "CreateDatabase API call should succeed")
	require.NotNil(t, createResp.Task, "CreateDatabase should return a task")
	require.NotNil(t, createResp.Database, "CreateDatabase should return a database")

	dbID := createResp.Database.ID

	// Register cleanup to force-delete the database
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cleanupCancel()

		t.Logf("cleaning up database %s", dbID)
		resp, err := fixture.Client.DeleteDatabase(cleanupCtx, &controlplane.DeleteDatabasePayload{
			DatabaseID: dbID,
			Force:      true,
		})
		if err != nil {
			if !errors.Is(err, client.ErrNotFound) {
				t.Logf("failed to cleanup database %s: %s", dbID, err)
			}
			return
		}
		_, _ = fixture.Client.WaitForDatabaseTask(cleanupCtx, &controlplane.GetDatabaseTaskPayload{
			DatabaseID: dbID,
			TaskID:     resp.Task.TaskID,
		})
	})

	task, err := fixture.Client.WaitForDatabaseTask(ctx, &controlplane.GetDatabaseTaskPayload{
		DatabaseID: dbID,
		TaskID:     createResp.Task.TaskID,
	})
	require.NoError(t, err, "WaitForDatabaseTask should not return a transport error")
	require.Equal(t, client.TaskStatusCompleted, task.Status, "Create task should have completed successfully")

	// --- Step 2: Update with unsupported service version (expect rejection) ---

	t.Log("Updating database with MCP service using unsupported version")

	_, err = fixture.Client.UpdateDatabase(ctx, &controlplane.UpdateDatabasePayload{
		DatabaseID: dbID,
		Request: &controlplane.UpdateDatabaseRequest{
			Spec: baseSpec([]*controlplane.ServiceSpec{
				{
					ServiceID:   "mcp-server",
					ServiceType: "mcp",
					ConnectAs:   "admin",
					Version:     "99.99.99", // Unsupported version - rejected at submit time
					HostIds:     []controlplane.Identifier{controlplane.Identifier(host1)},
					Port:        pointerTo(0),
					Config: map[string]any{
						"llm_enabled":       true,
						"llm_provider":      "anthropic",
						"llm_model":         "claude-sonnet-5-5",
						"anthropic_api_key": "sk-ant-test-key-12345",
					},
				},
			}),
		},
	})
	require.Error(t, err, "UpdateDatabase should reject an unsupported service version")
	assert.ErrorIs(t, err, client.ErrInvalidInput, "Error should be invalid input")
	assert.Contains(t, err.Error(), "99.99.99", "Error should name the unsupported version")
	t.Logf("UpdateDatabase rejected as expected: %s", err)

	// The rejected update must not have been applied
	db, err := fixture.Client.GetDatabase(ctx, &controlplane.GetDatabasePayload{
		DatabaseID: dbID,
	})
	require.NoError(t, err, "GetDatabase should succeed")
	assert.Equal(t, "available", db.State, "Database should still be available after a rejected update")
	assert.Empty(t, db.ServiceInstances, "Rejected update should not create service instances")

	// --- Step 3: Update database with corrected service version (expect recovery) ---

	t.Log("Updating database with corrected service version")

	updateResp, err := fixture.Client.UpdateDatabase(ctx, &controlplane.UpdateDatabasePayload{
		DatabaseID: dbID,
		Request: &controlplane.UpdateDatabaseRequest{
			Spec: &controlplane.DatabaseSpec{
				DatabaseName: "test_mcp_recovery",
				DatabaseUsers: []*controlplane.DatabaseUserSpec{
					{
						Username:   "admin",
						Password:   pointerTo("testpassword"),
						DbOwner:    pointerTo(true),
						Attributes: []string{"LOGIN", "SUPERUSER"},
					},
				},
				Port:        pointerTo(0),
				PatroniPort: pointerTo(0),
				Nodes: []*controlplane.DatabaseNodeSpec{
					{
						Name:    "n1",
						HostIds: []controlplane.Identifier{controlplane.Identifier(host1)},
					},
				},
				Services: []*controlplane.ServiceSpec{
					{
						ServiceID:   "mcp-server",
						ServiceType: "mcp",
						ConnectAs:   "admin",
						Version:     "latest", // Corrected version
						HostIds:     []controlplane.Identifier{controlplane.Identifier(host1)},
						Port:        pointerTo(0),
						Config: map[string]any{
							"llm_enabled":       true,
							"llm_provider":      "anthropic",
							"llm_model":         "claude-sonnet-5-5",
							"anthropic_api_key": "sk-ant-test-key-12345",
						},
					},
				},
			},
		},
	})
	require.NoError(t, err, "UpdateDatabase API call should succeed")
	require.NotNil(t, updateResp.Task, "UpdateDatabase should return a task")

	t.Log("Waiting for update task to complete")

	updateTask, err := fixture.Client.WaitForDatabaseTask(ctx, &controlplane.GetDatabaseTaskPayload{
		DatabaseID: dbID,
		TaskID:     updateResp.Task.TaskID,
	})
	require.NoError(t, err, "WaitForDatabaseTask should not return a transport error")
	require.Equal(t, client.TaskStatusCompleted, updateTask.Status, "Update task should have completed successfully")

	t.Log("Update task completed, verifying database recovered")

	// Verify the database is now available
	db, err = fixture.Client.GetDatabase(ctx, &controlplane.GetDatabasePayload{
		DatabaseID: dbID,
	})
	require.NoError(t, err, "GetDatabase should succeed after update")
	assert.Equal(t, "available", db.State, "Database should be available after recovery update")

	// Service instance creation can lag briefly behind the database
	// reaching "available", so poll instead of asserting immediately.
	if len(db.ServiceInstances) == 0 {
		t.Log("Service instance not yet present, waiting for it to appear...")

		instanceDeadline := time.Now().Add(1 * time.Minute)
		for time.Now().Before(instanceDeadline) && len(db.ServiceInstances) == 0 {
			time.Sleep(2 * time.Second)

			db, err = fixture.Client.GetDatabase(ctx, &controlplane.GetDatabasePayload{
				DatabaseID: dbID,
			})
			require.NoError(t, err, "Failed to refresh database")
		}
	}

	// Service instance should now exist
	require.NotNil(t, db.ServiceInstances, "ServiceInstances should not be nil after recovery")
	require.Len(t, db.ServiceInstances, 1, "Expected 1 service instance after recovery")

	serviceInstance := db.ServiceInstances[0]
	assert.Equal(t, "mcp-server", serviceInstance.ServiceID, "Service ID should match")
	assert.Equal(t, string(host1), serviceInstance.HostID, "Host ID should match")

	t.Logf("Service instance created: %s (state: %s)", serviceInstance.ServiceInstanceID, serviceInstance.State)

	// Wait for service to become running if it's still creating
	if serviceInstance.State != "running" {
		t.Log("Service is not yet running, waiting...")

		maxWait := 5 * time.Minute
		pollInterval := 5 * time.Second
		deadline := time.Now().Add(maxWait)

		for time.Now().Before(deadline) {
			db, err = fixture.Client.GetDatabase(ctx, &controlplane.GetDatabasePayload{
				DatabaseID: dbID,
			})
			require.NoError(t, err, "Failed to refresh database")

			if len(db.ServiceInstances) > 0 && db.ServiceInstances[0].State == "running" {
				t.Log("Service has recovered and is now running")
				break
			}

			time.Sleep(pollInterval)
		}
	}

	require.Len(t, db.ServiceInstances, 1, "Service instance should still exist after wait")
	assert.Equal(t, "running", db.ServiceInstances[0].State, "Service should be running after recovery")

	t.Logf("Service instance recovered: %s (state: %s)", db.ServiceInstances[0].ServiceInstanceID, db.ServiceInstances[0].State)
	t.Log("Service recovery test completed successfully")
}

// TestUpdateDatabaseServiceStable tests that updating a database without changing
// the service spec does not delete or recreate the service instance. This is the
// core behavior that PLAT-412 fixes: service resources participate in the normal
// reconciliation cycle and are left untouched when unchanged.
func TestUpdateDatabaseServiceStable(t *testing.T) {
	t.Parallel()

	fixture.SkipIfServicePackagesNotInstalled(t)

	host1 := fixture.HostIDs()[0]

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	t.Log("Creating database with MCP service")

	db := fixture.NewDatabaseFixture(ctx, t, &controlplane.CreateDatabaseRequest{
		Spec: &controlplane.DatabaseSpec{
			DatabaseName: "test_service_stable",
			DatabaseUsers: []*controlplane.DatabaseUserSpec{
				{
					Username:   "admin",
					Password:   pointerTo("testpassword"),
					DbOwner:    pointerTo(true),
					Attributes: []string{"LOGIN", "SUPERUSER"},
				},
			},
			Port:        pointerTo(0),
			PatroniPort: pointerTo(0),
			Nodes: []*controlplane.DatabaseNodeSpec{
				{
					Name:    "n1",
					HostIds: []controlplane.Identifier{controlplane.Identifier(host1)},
				},
			},
			Services: []*controlplane.ServiceSpec{
				{
					ServiceID:   "mcp-server",
					ServiceType: "mcp",
					ConnectAs:   "admin",
					Version:     "latest",
					HostIds:     []controlplane.Identifier{controlplane.Identifier(host1)},
					Port:        pointerTo(0),
					Config: map[string]any{
						"llm_enabled":       true,
						"llm_provider":      "anthropic",
						"llm_model":         "claude-sonnet-5-5",
						"anthropic_api_key": "sk-ant-test-key-stable",
					},
				},
			},
		},
	})

	require.Len(t, db.ServiceInstances, 1, "Expected 1 service instance")

	// Wait for service to reach "running" state before recording baseline
	if db.ServiceInstances[0].State != "running" {
		t.Log("Service not yet running, waiting...")
		deadline := time.Now().Add(5 * time.Minute)
		for time.Now().Before(deadline) {
			time.Sleep(5 * time.Second)
			err := db.Refresh(ctx)
			require.NoError(t, err, "Failed to refresh database")
			if len(db.ServiceInstances) > 0 && db.ServiceInstances[0].State == "running" {
				break
			}
		}
	}
	require.Equal(t, "running", db.ServiceInstances[0].State, "Service should be running")

	// Record identifiers before the update to verify stability after
	serviceInstanceID := db.ServiceInstances[0].ServiceInstanceID
	createdAtBefore := db.ServiceInstances[0].CreatedAt
	var containerIDBefore string
	if db.ServiceInstances[0].Status != nil && db.ServiceInstances[0].Status.ContainerID != nil {
		containerIDBefore = *db.ServiceInstances[0].Status.ContainerID
	}

	t.Logf("Service instance %s: created_at=%s, container_id=%s", serviceInstanceID, createdAtBefore, containerIDBefore)

	t.Log("Updating database with a postgres config change (service unchanged)")

	// Update database with a non-service change (add a postgresql_conf setting).
	// The service spec is identical — the service should not be touched.
	err := db.Update(ctx, UpdateOptions{
		Spec: &controlplane.DatabaseSpec{
			DatabaseName: "test_service_stable",
			DatabaseUsers: []*controlplane.DatabaseUserSpec{
				{
					Username:   "admin",
					Password:   pointerTo("testpassword"),
					DbOwner:    pointerTo(true),
					Attributes: []string{"LOGIN", "SUPERUSER"},
				},
			},
			Port:        pointerTo(0),
			PatroniPort: pointerTo(0),
			Nodes: []*controlplane.DatabaseNodeSpec{
				{
					Name:    "n1",
					HostIds: []controlplane.Identifier{controlplane.Identifier(host1)},
					PostgresqlConf: map[string]any{
						"log_min_duration_statement": "1000",
					},
				},
			},
			Services: []*controlplane.ServiceSpec{
				{
					ServiceID:   "mcp-server",
					ServiceType: "mcp",
					ConnectAs:   "admin",
					Version:     "latest",
					HostIds:     []controlplane.Identifier{controlplane.Identifier(host1)},
					Port:        pointerTo(0),
					Config: map[string]any{
						"llm_enabled":       true,
						"llm_provider":      "anthropic",
						"llm_model":         "claude-sonnet-5-5",
						"anthropic_api_key": "sk-ant-test-key-stable",
					},
				},
			},
		},
	})
	require.NoError(t, err, "Failed to update database")

	t.Log("Database updated, verifying service instance was not restarted")

	// Verify the service instance still exists and is running
	require.Len(t, db.ServiceInstances, 1, "Should still have 1 service instance")
	assert.Equal(t, "running", db.ServiceInstances[0].State, "Service should still be running")
	assert.Equal(t, serviceInstanceID, db.ServiceInstances[0].ServiceInstanceID, "Service instance ID should be unchanged")

	// The key assertions: created_at and container ID should be unchanged,
	// proving the service was not deleted/recreated during the database update.
	// (updated_at is NOT checked because the service instance monitor
	// periodically writes health status, which legitimately bumps it.)
	assert.Equal(t, createdAtBefore, db.ServiceInstances[0].CreatedAt, "Service created_at should be unchanged (service was not recreated)")

	if containerIDBefore != "" && db.ServiceInstances[0].Status != nil && db.ServiceInstances[0].Status.ContainerID != nil {
		assert.Equal(t, containerIDBefore, *db.ServiceInstances[0].Status.ContainerID, "Container ID should be unchanged (container was not restarted)")
	}

	t.Logf("Service instance %s stable after database update", serviceInstanceID)
	t.Log("Service stability test completed successfully")
}

// TestUpdateMCPServiceConfig tests that updating a service's config (e.g.,
// changing the LLM model) triggers a successful database update and the service
// instance remains running. This exercises the MCPConfigResource.Update() path
// where config.yaml is regenerated while tokens.yaml/users.yaml are preserved.
func TestUpdateMCPServiceConfig(t *testing.T) {
	t.Parallel()

	fixture.SkipIfServicePackagesNotInstalled(t)

	host1 := fixture.HostIDs()[0]

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	t.Log("Creating database with MCP service (claude-sonnet-5-5)")

	db := fixture.NewDatabaseFixture(ctx, t, &controlplane.CreateDatabaseRequest{
		Spec: &controlplane.DatabaseSpec{
			DatabaseName: "test_update_mcp_config",
			DatabaseUsers: []*controlplane.DatabaseUserSpec{
				{
					Username:   "admin",
					Password:   pointerTo("testpassword"),
					DbOwner:    pointerTo(true),
					Attributes: []string{"LOGIN", "SUPERUSER"},
				},
			},
			Port:        pointerTo(0),
			PatroniPort: pointerTo(0),
			Nodes: []*controlplane.DatabaseNodeSpec{
				{
					Name:    "n1",
					HostIds: []controlplane.Identifier{controlplane.Identifier(host1)},
				},
			},
			Services: []*controlplane.ServiceSpec{
				{
					ServiceID:   "mcp-server",
					ServiceType: "mcp",
					ConnectAs:   "admin",
					Version:     "latest",
					HostIds:     []controlplane.Identifier{controlplane.Identifier(host1)},
					Port:        pointerTo(0),
					Config: map[string]any{
						"llm_enabled":       true,
						"llm_provider":      "anthropic",
						"llm_model":         "claude-sonnet-5-5",
						"anthropic_api_key": "sk-ant-test-key-config",
					},
				},
			},
		},
	})

	require.Len(t, db.ServiceInstances, 1, "Expected 1 service instance")

	// Wait for service to reach "running" state before recording baseline
	if db.ServiceInstances[0].State != "running" {
		t.Log("Service not yet running, waiting...")
		deadline := time.Now().Add(5 * time.Minute)
		for time.Now().Before(deadline) {
			time.Sleep(5 * time.Second)
			err := db.Refresh(ctx)
			require.NoError(t, err, "Failed to refresh database")
			if len(db.ServiceInstances) > 0 && db.ServiceInstances[0].State == "running" {
				break
			}
		}
	}
	require.Equal(t, "running", db.ServiceInstances[0].State, "Service should be running")

	// Record identifiers before the update to verify stability after
	serviceInstanceID := db.ServiceInstances[0].ServiceInstanceID
	createdAtBefore := db.ServiceInstances[0].CreatedAt

	t.Logf("Baseline: service_instance_id=%s, created_at=%s", serviceInstanceID, createdAtBefore)

	t.Log("Updating database with changed service config (claude-sonnet-5-5 -> claude-haiku-4-5)")

	// Update database with a changed service config (different LLM model).
	// This should trigger MCPConfigResource.Update() to regenerate config.yaml
	// without deleting/recreating the service instance.
	err := db.Update(ctx, UpdateOptions{
		Spec: &controlplane.DatabaseSpec{
			DatabaseName: "test_update_mcp_config",
			DatabaseUsers: []*controlplane.DatabaseUserSpec{
				{
					Username:   "admin",
					Password:   pointerTo("testpassword"),
					DbOwner:    pointerTo(true),
					Attributes: []string{"LOGIN", "SUPERUSER"},
				},
			},
			Port:        pointerTo(0),
			PatroniPort: pointerTo(0),
			Nodes: []*controlplane.DatabaseNodeSpec{
				{
					Name:    "n1",
					HostIds: []controlplane.Identifier{controlplane.Identifier(host1)},
				},
			},
			Services: []*controlplane.ServiceSpec{
				{
					ServiceID:   "mcp-server",
					ServiceType: "mcp",
					ConnectAs:   "admin",
					Version:     "latest",
					HostIds:     []controlplane.Identifier{controlplane.Identifier(host1)},
					Port:        pointerTo(0),
					Config: map[string]any{
						"llm_enabled":       true,
						"llm_provider":      "anthropic",
						"llm_model":         "claude-haiku-4-5",
						"anthropic_api_key": "sk-ant-test-key-config",
					},
				},
			},
		},
	})
	require.NoError(t, err, "Failed to update database")

	t.Log("Database updated, verifying service instance was updated in-place")

	// Verify the service instance still exists
	require.Len(t, db.ServiceInstances, 1, "Should still have 1 service instance")

	// The service instance may briefly show "creating" after the update before
	// the monitor converges to "running". Poll until it settles.
	if db.ServiceInstances[0].State != "running" {
		t.Logf("Service state is %q, waiting for running...", db.ServiceInstances[0].State)
		deadline := time.Now().Add(5 * time.Minute)
		for time.Now().Before(deadline) {
			time.Sleep(5 * time.Second)
			err = db.Refresh(ctx)
			require.NoError(t, err, "Failed to refresh database")
			if len(db.ServiceInstances) > 0 && db.ServiceInstances[0].State == "running" {
				break
			}
		}
	}
	require.Equal(t, "running", db.ServiceInstances[0].State, "Service should be running after update")

	// The key assertions: ServiceInstanceID and CreatedAt should be unchanged,
	// proving the service was updated in-place (config.yaml regenerated) rather
	// than deleted and recreated.
	assert.Equal(t, serviceInstanceID, db.ServiceInstances[0].ServiceInstanceID, "Service instance ID should be unchanged (not recreated)")
	assert.Equal(t, createdAtBefore, db.ServiceInstances[0].CreatedAt, "Service created_at should be unchanged (not recreated)")

	t.Logf("Service instance %s updated in-place after config change", serviceInstanceID)
	t.Log("MCP service config update test completed successfully")
}

// TestProvisionMCPServicePinnedVersion120 provisions an MCP service pinned
// explicitly to "1.2.0" (rather than "latest") and verifies it reaches running
// state, confirming the version resolves through GetServiceImage end to end.
func TestProvisionMCPServicePinnedVersion120(t *testing.T) {
	t.Parallel()

	fixture.SkipIfServicePackagesNotInstalled(t)

	// A systemd host only accepts the version that's installed on it, which
	// isn't necessarily 1.2.0.
	fixture.SkipIfServiceVersionChangesUnsupported(t)

	host1 := fixture.HostIDs()[0]

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	t.Log("Creating database with MCP service pinned to 1.2.0")

	db := fixture.NewDatabaseFixture(ctx, t, &controlplane.CreateDatabaseRequest{
		Spec: &controlplane.DatabaseSpec{
			DatabaseName: "test_mcp_pinned_1_2_0",
			DatabaseUsers: []*controlplane.DatabaseUserSpec{
				{
					Username:   "admin",
					Password:   pointerTo("testpassword"),
					DbOwner:    pointerTo(true),
					Attributes: []string{"LOGIN", "SUPERUSER"},
				},
			},
			Port:        pointerTo(0),
			PatroniPort: pointerTo(0),
			Nodes: []*controlplane.DatabaseNodeSpec{
				{
					Name:    "n1",
					HostIds: []controlplane.Identifier{controlplane.Identifier(host1)},
				},
			},
			Services: []*controlplane.ServiceSpec{
				{
					ServiceID:   "mcp-server",
					ServiceType: "mcp",
					ConnectAs:   "admin",
					Version:     "1.2.0",
					HostIds:     []controlplane.Identifier{controlplane.Identifier(host1)},
					Port:        pointerTo(0),
					Config: map[string]any{
						"llm_enabled":       true,
						"llm_provider":      "anthropic",
						"llm_model":         "claude-sonnet-5-5",
						"anthropic_api_key": "sk-ant-test-key-pinned-120",
					},
				},
			},
		},
	})

	require.Len(t, db.ServiceInstances, 1, "Expected 1 service instance")

	si := waitForServiceRunning(ctx, t, db, db.ServiceInstances[0].ServiceInstanceID, 5*time.Minute)
	require.NotNil(t, si.Status, "service instance status should be populated once running")
	require.NotNil(t, si.Status.ImageVersion, "service instance image version should be populated once running")
	assert.Contains(t, *si.Status.ImageVersion, "1.2.0", "running container should use the pinned 1.2.0 image")
}

// TestUpdateMCPServiceVersion is the PLAT-715 regression test: it fetches a
// database via GetDatabase (which strips secret config fields such as
// anthropic_api_key), mutates only the service's Version in that fetched spec,
// and feeds it straight back into UpdateDatabase without resupplying the
// stripped secret. Before the PLAT-715 fix this always 400s, because config
// validation unconditionally required the secret back. It also verifies the
// service actually moves to the new pinned version. Upgrading from 1.1.0 to
// 1.2.0 additionally covers the image's switch from a UBI to an Alpine base:
// the new container must start on the data directory the old one populated
// and pass the health check, which can no longer rely on curl.
func TestUpdateMCPServiceVersion(t *testing.T) {
	t.Parallel()

	fixture.SkipIfServiceVersionChangesUnsupported(t)
	fixture.SkipIfServicePackagesNotInstalled(t)

	host1 := fixture.HostIDs()[0]

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	t.Log("Creating database with MCP service pinned to 1.1.0")

	db := fixture.NewDatabaseFixture(ctx, t, &controlplane.CreateDatabaseRequest{
		Spec: &controlplane.DatabaseSpec{
			DatabaseName: "test_mcp_version_update",
			DatabaseUsers: []*controlplane.DatabaseUserSpec{
				{
					Username:   "admin",
					Password:   pointerTo("testpassword"),
					DbOwner:    pointerTo(true),
					Attributes: []string{"LOGIN", "SUPERUSER"},
				},
			},
			Port:        pointerTo(0),
			PatroniPort: pointerTo(0),
			Nodes: []*controlplane.DatabaseNodeSpec{
				{
					Name:    "n1",
					HostIds: []controlplane.Identifier{controlplane.Identifier(host1)},
				},
			},
			Services: []*controlplane.ServiceSpec{
				{
					ServiceID:   "mcp-server",
					ServiceType: "mcp",
					ConnectAs:   "admin",
					Version:     "1.1.0",
					HostIds:     []controlplane.Identifier{controlplane.Identifier(host1)},
					Port:        pointerTo(0),
					Config: map[string]any{
						"llm_enabled":       true,
						"llm_provider":      "anthropic",
						"llm_model":         "claude-sonnet-5-5",
						"anthropic_api_key": "sk-ant-test-key-version-update",
					},
				},
			},
		},
	})

	require.Len(t, db.ServiceInstances, 1, "Expected 1 service instance")
	waitForServiceRunning(ctx, t, db, db.ServiceInstances[0].ServiceInstanceID, 5*time.Minute)

	t.Log("Fetching the database (this strips anthropic_api_key from the returned config)")
	require.NoError(t, db.Refresh(ctx), "failed to refresh database")

	var mcpSvc *controlplane.ServiceSpec
	for _, svc := range db.Spec.Services {
		if svc.ServiceID == "mcp-server" {
			mcpSvc = svc
		}
	}
	require.NotNil(t, mcpSvc, "mcp-server service should be present in the fetched spec")
	_, hasKey := mcpSvc.Config["anthropic_api_key"]
	require.False(t, hasKey, "anthropic_api_key should have been stripped from the GET response")

	t.Log("Bumping only the service version in the fetched spec, then feeding it back into UpdateDatabase")
	mcpSvc.Version = "1.2.0"

	err := db.Update(ctx, UpdateOptions{Spec: db.Spec})
	require.NoError(t, err, "UpdateDatabase should succeed even though the fetched spec never had anthropic_api_key to resupply")

	require.Len(t, db.ServiceInstances, 1, "Should still have 1 service instance")
	si := waitForServiceRunning(ctx, t, db, db.ServiceInstances[0].ServiceInstanceID, 5*time.Minute)
	require.NotNil(t, si.Status, "service instance status should be populated once running")
	require.NotNil(t, si.Status.ImageVersion, "service instance image version should be populated once running")
	assert.Contains(t, *si.Status.ImageVersion, "1.2.0", "service should be running the new pinned version after update")
}
