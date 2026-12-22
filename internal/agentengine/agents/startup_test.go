package agents

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
)

func TestStartupWaitReleasesOnlyRestoredAgents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Controller{}
		s.agents = map[string]Agent{}
		for _, id := range []string{"agent-first", "agent-second", "agent-stopped"} {
			a := Agent{ID: id, Role: RoleWorker, RuntimeKind: RuntimeKindCodex, ProfileComplete: true, DesiredState: DesiredStateRunning}
			if id == "agent-stopped" {
				a.DesiredState = DesiredStateStopped
			}
			s.agents[id] = a
		}
		s.PrepareConfiguredAgentsStartup()
		s.PrepareManagerStartup()
		s.PrepareConfiguredAgentsStartup()
		done := make(chan string, 4)
		for _, id := range []string{"u-first", "agent-second", "manager", "agent-stopped"} {
			go func() {
				if err := s.WaitForStartup(t.Context(), id); err == nil {
					done <- id
				}
			}()
		}
		synctest.Wait()
		if len(done) != 1 || <-done != "agent-stopped" {
			t.Fatal("unexpected startup eligibility")
		}
		s.finishBootAgent("agent-first")
		if <-done != "u-first" {
			t.Fatal("unexpected release")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if !errors.Is(s.WaitForStartup(ctx, "agent-second"), context.Canceled) {
			t.Fatal("canceled wait succeeded")
		}
		s.finishConfiguredAgentsStartup()
		if <-done != "agent-second" {
			t.Fatal("workers must not wait for manager")
		}
		s.FinishManagerStartup()
		if <-done != "manager" {
			t.Fatal("manager wait did not finish")
		}
	})
}
