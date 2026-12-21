package runner

import "github.com/inbox-dev/inbox/internal/settings"

func (s *Service) activeSubtaskCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, job := range s.active {
		if job != nil && job.isSubtask {
			count++
		}
	}
	return count
}

func (s *Service) canStartSubtask(cfg settings.Config) bool {
	return s.activeSubtaskCount() < cfg.EffectiveSubtaskMaxConcurrent()
}

func (s *Service) trackActive(id string, job *process) {
	s.mu.Lock()
	s.active[id] = job
	s.sleepGuard.sync(len(s.active))
	s.mu.Unlock()
}

func (s *Service) trackActiveIfFree(id string, job *process) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[id] != nil {
		return false
	}
	s.active[id] = job
	s.sleepGuard.sync(len(s.active))
	return true
}

func (s *Service) untrackActive(id string, job *process) {
	s.mu.Lock()
	if job == nil || s.active[id] == job {
		delete(s.active, id)
	}
	s.sleepGuard.sync(len(s.active))
	s.mu.Unlock()
}

func (s *Service) finishActive(id string, job *process) (interrupted, wasSubtask bool) {
	s.mu.Lock()
	interrupted = job.interrupted
	wasSubtask = job.isSubtask
	if s.active[id] == job {
		delete(s.active, id)
	}
	s.sleepGuard.sync(len(s.active))
	s.mu.Unlock()
	return interrupted, wasSubtask
}

func (s *Service) syncSleepGuard() {
	s.mu.Lock()
	s.sleepGuard.sync(len(s.active))
	s.mu.Unlock()
}
