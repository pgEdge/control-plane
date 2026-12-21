package scheduler

import (
	"context"
	"fmt"
	"path"
	"sync"
	"time"

	"github.com/go-co-op/gocron"
	"github.com/rs/zerolog"
	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/pgEdge/control-plane/server/internal/logging"
	"github.com/pgEdge/control-plane/server/internal/storage"
)

type Service struct {
	logger     zerolog.Logger
	store      *ScheduledJobStore
	executor   WorkflowExecutor
	etcdClient *clientv3.Client
	scheduler  *gocron.Scheduler
	elector    *Elector
	runners    map[string]*gocron.Job
	watchOp    storage.WatchOp[*StoredScheduledJob]
	errCh      chan error
	mu         sync.RWMutex
}

// NewService initializes a new scheduled job service with a scheduler and job store.
func NewService(
	loggerFactory *logging.Factory,
	store *ScheduledJobStore,
	executor WorkflowExecutor,
	etcdClient *clientv3.Client,
	elector *Elector,
) *Service {
	return &Service{
		logger:     loggerFactory.Logger(logging.ComponentSchedulerService),
		store:      store,
		executor:   executor,
		etcdClient: etcdClient,
		elector:    elector,
		runners:    make(map[string]*gocron.Job),
		errCh:      make(chan error, 1),
	}
}

func (s *Service) Start(ctx context.Context) error {
	s.logger.Debug().Msg("starting scheduler service")

	if err := s.elector.Start(ctx); err != nil {
		return fmt.Errorf("failed to start elector: %w", err)
	}

	go func() {
		select {
		case <-ctx.Done():
			return
		case err := <-s.elector.Error():
			s.errCh <- err
		}
	}()

	scheduler := gocron.NewScheduler(time.UTC)
	scheduler.WithDistributedElector(s.elector)
	s.scheduler = scheduler

	if err := s.watchJobChanges(ctx); err != nil {
		return err
	}
	s.scheduler.StartAsync()

	return nil
}

func (s *Service) Shutdown() error {
	s.logger.Debug().Msg("shutting down scheduler service")
	s.scheduler.Stop()

	if s.watchOp != nil {
		s.logger.Debug().Msg("closing scheduled job watch")
		s.watchOp.Close()
	}

	return nil
}

func (s *Service) registerJob(ctx context.Context, job *StoredScheduledJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.runners[job.ID]; exists {
		return nil
	}

	runner, err := NewScheduledJobRunner(job, s.executor, s.logger, s.store)
	if err != nil {
		return fmt.Errorf("failed to create job runner for job '%s': %w", job.ID, err)
	}

	gocronJob, err := s.scheduler.Cron(job.CronExpr).Tag(job.ID).Do(func() {
		runner.Run(ctx)
	})
	if err != nil {
		return fmt.Errorf("failed to schedule job '%s': %w", job.ID, err)
	}

	s.runners[job.ID] = gocronJob
	s.logger.Debug().Str("job_id", job.ID).Msg("registered scheduled job")
	return nil
}

func (s *Service) UnregisterJob(jobID string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if job, ok := s.runners[jobID]; ok {
		s.scheduler.RemoveByReference(job)
		delete(s.runners, jobID)
		s.logger.Debug().Str("job_id", jobID).Msg("unregistered scheduled job")
	}
}

func (s *Service) RegisterJob(ctx context.Context, job *StoredScheduledJob) error {
	if err := s.store.Put(job).Exec(ctx); err != nil {
		return fmt.Errorf("failed to store job: %w", err)
	}
	return s.registerJob(ctx, job)
}

// ScheduleLocalJob schedules a job on this host without storing it, so that
// each host schedules it from its own configuration. Like a stored job, it
// only runs on the scheduler leader. It replaces any job with the same ID.
func (s *Service) ScheduleLocalJob(ctx context.Context, job *StoredScheduledJob) error {
	s.UnregisterJob(job.ID)
	return s.registerJob(ctx, job)
}

func (s *Service) DeleteJob(ctx context.Context, jobID string) error {
	if _, err := s.store.Delete(jobID).Exec(ctx); err != nil {
		return fmt.Errorf("failed to delete job: %w", err)
	}
	s.UnregisterJob(jobID)
	return nil
}

func (s *Service) JobExists(jobID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, exists := s.runners[jobID]
	return exists
}

func (s *Service) ListScheduledJobs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	ids := make([]string, 0, len(s.runners))
	for id := range s.runners {
		ids = append(ids, id)
	}
	return ids
}
func (s *Service) watchJobChanges(ctx context.Context) error {
	s.logger.Debug().Msg("watching for scheduled job changes")

	s.watchOp = s.store.WatchJobs()
	err := s.watchOp.Watch(ctx, func(e *storage.Event[*StoredScheduledJob]) error {
		switch e.Type {
		case storage.EventTypePut:
			s.logger.Debug().Str("job_id", e.Value.ID).Msg("detected job creation or update")
			if err := s.registerJob(ctx, e.Value); err != nil {
				return fmt.Errorf("failed to register job from watch: %w", err)
			}
		case storage.EventTypeDelete:
			jobID := path.Base(e.Key)
			s.logger.Debug().Str("job_id", jobID).Msg("detected job deletion")
			s.UnregisterJob(jobID)
		case storage.EventTypeError:
			s.logger.Warn().Err(e.Err).Msg("encountered error in watch")
		case storage.EventTypeUnknown:
			s.logger.Debug().Msg("encountered unknown watch event type")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to initialize job watch: %w", err)
	}
	s.watchOp.PropagateErrors(ctx, s.errCh)

	return nil
}

func (s *Service) Error() <-chan error {
	return s.errCh
}
