package participant

import (
	"context"
	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentengine/enginetest"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/assets"
	"csgclaw/internal/config"
	"csgclaw/internal/im"
	"csgclaw/internal/mcpschema"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/sandbox"
	"csgclaw/internal/sandbox/sandboxtest"
	hub "csgclaw/internal/template"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type repairGetErrorAgents struct {
	agentengine.AgentInterface
	err error
}

func (a repairGetErrorAgents) Get(context.Context, string, agentengine.AgentGetOptions) (agentengine.Agent, error) {
	return agentengine.Agent{}, a.err
}

func TestCreateAgentParticipantUsesStableParticipantIDForDefaultAgentID(t *testing.T) {
	agentSvc := mustNewAgentService(t)
	imSvc := im.NewService()
	store := NewMemoryStore(nil)
	svc := NewService(store, WithAgentEngine(agentengine.New(agentSvc)), WithIMService(imSvc))

	created, err := svc.Create(context.Background(), CreateRequest{
		ID:      "qa",
		Channel: ChannelCSGClaw,
		Type:    TypeAgent,
		Name:    "QA-Display-Name",
		ChannelUser: ChannelUserSpec{
			Ref:  "u-qa",
			Kind: ChannelUserKindLocalUserID,
		},
		AgentBinding: AgentBindingSpec{
			Mode: BindingModeCreate,
			Agent: &agent.CreateAgentSpec{
				Name:        "QA-Display-Name",
				Role:        agent.RoleWorker,
				RuntimeKind: agent.RuntimeKindCodex,
				Image:       "agent-image:test",
			},
		},
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if created.ID != "pt-qa" {
		t.Fatalf("participant ID = %q, want pt-qa", created.ID)
	}
	if created.AgentID != "agent-qa" {
		t.Fatalf("agent ID = %q, want agent-qa", created.AgentID)
	}
	if _, ok := agentSvc.Agent("u-qa"); !ok {
		t.Fatal("agent u-qa was not created")
	}
	if _, ok := agentSvc.Agent("u-qa-display-name"); ok {
		t.Fatal("agent ID was derived from editable display name")
	}
	if user, ok := imSvc.User("user-qa"); !ok || !strings.EqualFold(user.Name, "QA-Display-Name") {
		t.Fatalf("channel user = %+v, ok=%v; want user-qa display user", user, ok)
	}
}

func TestCreateParticipantKeepsAvatarOnIMUserOnly(t *testing.T) {
	agentSvc := mustNewAgentService(t)
	imSvc := im.NewService()
	store := NewMemoryStore(nil)
	svc := NewService(store, WithAgentEngine(agentengine.New(agentSvc)), WithIMService(imSvc))

	created, err := svc.Create(context.Background(), CreateRequest{
		ID:      "qa",
		Channel: ChannelCSGClaw,
		Type:    TypeAgent,
		Name:    "QA",
		ChannelUser: ChannelUserSpec{
			Ref:  "u-qa",
			Kind: ChannelUserKindLocalUserID,
		},
		AgentBinding: AgentBindingSpec{
			Mode: BindingModeCreate,
			Agent: &agent.CreateAgentSpec{
				Name:        "QA",
				Role:        agent.RoleWorker,
				RuntimeKind: agent.RuntimeKindCodex,
				Image:       "agent-image:test",
			},
		},
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if created.Avatar != "" {
		t.Fatalf("participant avatar = %q, want empty", created.Avatar)
	}
	if user, ok := imSvc.User("user-qa"); !ok || !containsBuiltInAvatar(user.Avatar) {
		t.Fatalf("channel user = %+v, ok=%v; want a built-in user-owned avatar", user, ok)
	}
	if runtimeAgent, ok := agentSvc.Agent("u-qa"); !ok || runtimeAgent.Avatar != "" {
		t.Fatalf("agent = %+v, ok=%v; want empty avatar", runtimeAgent, ok)
	}
}

func TestCreateAgentParticipantReplacesInitialsWithBuiltInAvatar(t *testing.T) {
	agentSvc := mustNewAgentService(t)
	imSvc := im.NewService()
	if _, _, err := imSvc.EnsureAgentUser(im.EnsureAgentUserRequest{
		ID: "user-qa", Name: "QA", Role: agent.RoleWorker,
	}); err != nil {
		t.Fatalf("seed channel user: %v", err)
	}
	store := NewMemoryStore(nil)
	svc := NewService(store, WithAgentEngine(agentengine.New(agentSvc)), WithIMService(imSvc))

	if _, err := svc.Create(context.Background(), CreateRequest{
		ID:      "qa",
		Channel: ChannelCSGClaw,
		Type:    TypeAgent,
		Name:    "QA",
		ChannelUser: ChannelUserSpec{
			Ref: "user-qa", Kind: ChannelUserKindLocalUserID,
		},
		AgentBinding: AgentBindingSpec{
			Mode: BindingModeCreate,
			Agent: &agent.CreateAgentSpec{
				Name: "QA", Role: agent.RoleWorker, RuntimeKind: agent.RuntimeKindCodex, Image: "agent-image:test",
			},
		},
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	user, ok := imSvc.User("user-qa")
	if !ok || !containsBuiltInAvatar(user.Avatar) {
		t.Fatalf("channel user = %+v, ok=%v; want initials replaced by a built-in avatar", user, ok)
	}
}

func containsBuiltInAvatar(avatar string) bool {
	for _, candidate := range builtInAvatarOptions {
		if avatar == candidate {
			return true
		}
	}
	return false
}

func TestCreateAgentParticipantCanReuseExistingAgentWithDifferentParticipantID(t *testing.T) {
	agentSvc := mustNewAgentService(t)
	imSvc := im.NewService()
	store := NewMemoryStore(nil)
	svc := NewService(store, WithAgentEngine(agentengine.New(agentSvc)), WithIMService(imSvc))

	if _, err := agentSvc.CreateRecord(context.Background(), agent.CreateRequest{
		Spec: agent.CreateAgentSpec{
			ID:          "u-qa",
			Name:        "QA-Runtime",
			Role:        agent.RoleWorker,
			RuntimeKind: agent.RuntimeKindCodex,
			Image:       "agent-image:test",
		},
	}); err != nil {
		t.Fatalf("seed agent: %v", err)
	}

	created, err := svc.Create(context.Background(), CreateRequest{
		ID:            "test",
		Channel:       ChannelFeishu,
		Type:          TypeAgent,
		Name:          "QA Feishu",
		ChannelAppRef: "cli_xxx",
		ChannelUser: ChannelUserSpec{
			Ref:  "ou_xxx",
			Kind: ChannelUserKindOpenID,
		},
		AgentBinding: AgentBindingSpec{
			Mode:    BindingModeReuse,
			AgentID: "u-qa",
		},
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if created.ID != "pt-test" || created.AgentID != "agent-qa" {
		t.Fatalf("created participant = %+v, want id pt-test bound to agent-qa", created)
	}
	if created.ChannelUserRef != "ou_xxx" || created.ChannelAppRef != "cli_xxx" {
		t.Fatalf("created participant channel identity = %+v, want Feishu app/open_id scope", created)
	}
}

func TestCreateCSGClawAgentParticipantRequiresAgentBinding(t *testing.T) {
	imSvc := im.NewService()
	store := NewMemoryStore(nil)
	svc := NewService(store, WithIMService(imSvc))

	_, err := svc.Create(context.Background(), CreateRequest{
		ID:      "gitlab-worker",
		Channel: ChannelCSGClaw,
		Type:    TypeAgent,
		Name:    "gitlab-worker",
	})
	if err == nil {
		t.Fatal("Create() error = nil, want validation error")
	}
	if !strings.Contains(err.Error(), "agent_binding.mode") {
		t.Fatalf("Create() error = %v, want agent_binding.mode validation", err)
	}
	if got := store.List(ListOptions{Channel: ChannelCSGClaw}); len(got) != 0 {
		t.Fatalf("participants = %+v, want none after missing agent binding", got)
	}
	if _, ok := store.Get(ChannelCSGClaw, "pt-gitlab-worker"); ok {
		t.Fatal("participant was saved despite missing agent binding")
	}
	if _, ok := imSvc.User("user-gitlab-worker"); ok {
		t.Fatal("channel user was created despite missing agent binding")
	}
}

func TestRecoveryRequiresTheBoundIMUser(t *testing.T) {
	store := NewMemoryStore([]Participant{{
		ID: "pt-qa", Name: "QA", Channel: ChannelCSGClaw, Type: TypeAgent, AgentID: "agent-qa",
		ChannelUserRef: "user-qa-1a2b3c4d", ChannelUserKind: ChannelUserKindLocalUserID,
	}})
	users := im.NewServiceFromBootstrap(im.Bootstrap{Users: []im.User{
		{ID: "user-other", Name: "user-qa-1a2b3c4d", Role: "worker"},
		{ID: "user-qa", Name: "Original", Role: "worker"},
	}})
	engine := enginetest.NewMemoryClient()
	svc := NewService(store, WithAgentEngine(engine), WithIMService(users))
	_, err := svc.Create(t.Context(), CreateRequest{
		ID: "pt-qa", Name: "QA", Channel: ChannelCSGClaw, Type: TypeAgent,
		AgentBinding: AgentBindingSpec{Mode: BindingModeCreate, AgentID: "agent-qa", Agent: &agent.CreateAgentSpec{FromTemplate: "local.qa", RuntimeKind: agent.RuntimeKindCodex}},
	})
	if !errors.Is(err, im.ErrUserNotFound) {
		t.Fatalf("retry with a missing bound identity: %v", err)
	}
	if _, err := engine.Agents().Get(t.Context(), "agent-qa", agentengine.AgentGetOptions{}); agentengine.ErrorCodeOf(err) != agentengine.ErrorAgentNotFound {
		t.Fatalf("unexpected worker after retry: %v", err)
	}
	deleted, err := svc.RepairDanglingCSGClawAgentParticipants()
	if err != nil || len(deleted) != 1 || deleted[0].ID != "pt-qa" {
		t.Fatalf("startup repair: %+v, %v", deleted, err)
	}
	other, ok := users.LocalUserByID("user-other")
	if !ok || other.Name != "user-qa-1a2b3c4d" || other.AgentState == "deleted" {
		t.Fatalf("changed unrelated identity: %+v", other)
	}
}

type pausedAgentDeletion struct {
	agentengine.AgentInterface
	resume    <-chan struct{}
	provision <-chan struct{}
}

func (a pausedAgentDeletion) Delete(ctx context.Context, id string) error {
	if err := a.AgentInterface.Delete(ctx, id); err != nil {
		return err
	}
	<-a.resume
	return nil
}

func (a pausedAgentDeletion) Create(ctx context.Context, req agentengine.AgentCreateRequest) (agentengine.Agent, error) {
	<-a.provision
	return a.AgentInterface.Create(ctx, req)
}

func TestParticipantRetryDuringAgentDeletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := NewMemoryStore([]Participant{{
			ID: "pt-qa", Name: "QA", Channel: ChannelCSGClaw, Type: TypeAgent, AgentID: "agent-worker",
			ChannelUserRef: "user-qa", ChannelUserKind: ChannelUserKindLocalUserID,
		}})
		users := im.NewServiceFromBootstrap(im.Bootstrap{Users: []im.User{{ID: "user-qa", Name: "QA", Role: "worker"}}})
		engine := enginetest.NewMemoryClient(agentengine.Agent{ID: "agent-worker"})
		svc := NewService(store, WithIMService(users))
		resume := make(chan struct{})
		provision := make(chan struct{})
		svc.agents = pausedAgentDeletion{AgentInterface: engine.Agents(), resume: resume, provision: provision}
		removed := make(chan error, 1)
		go func() { _, err := svc.DeleteAgent(t.Context(), "agent-worker"); removed <- err }()
		synctest.Wait() // Worker removed; participant and user still exist.
		retried := make(chan error, 1)
		go func() {
			_, err := svc.Create(t.Context(), CreateRequest{
				ID: "pt-qa", Name: "QA", Channel: ChannelCSGClaw, Type: TypeAgent,
				AgentBinding: AgentBindingSpec{Mode: BindingModeCreate, AgentID: "worker", Agent: &agent.CreateAgentSpec{FromTemplate: "local.qa", RuntimeKind: agent.RuntimeKindCodex}},
			})
			retried <- err
		}()
		synctest.Wait()
		close(resume)
		if err := <-removed; err != nil {
			t.Fatal(err)
		}
		close(provision)
		if err := <-retried; !errors.Is(err, im.ErrAgentIdentityDeleted) {
			t.Fatalf("retry after delete: %v", err)
		}
		if _, ok := store.Get(ChannelCSGClaw, "pt-qa"); ok {
			t.Fatal("participant survived deletion")
		}
		user, ok := users.LocalUserByID("user-qa")
		if !ok || user.AgentState != "deleted" {
			t.Fatalf("expected retired user: %+v", user)
		}
		agents, err := engine.Agents().List(t.Context(), agentengine.AgentListOptions{})
		if err != nil || len(agents) != 0 {
			t.Fatalf("unexpected workers: %+v, %v", agents, err)
		}
	})
}

func TestImplicitBindingReusesOnlyLocalWorker(t *testing.T) {
	controller := mustNewAgentService(t)
	const id = "agent-review"
	if _, err := controller.CreateRecord(t.Context(), agent.CreateRequest{Spec: agent.CreateAgentSpec{
		ID: id, Name: "review", Role: agent.RoleWorker, RuntimeKind: agent.RuntimeKindCodex, Image: "agent-image:test",
	}}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(NewMemoryStore([]Participant{{ID: "pt-review", Channel: ChannelFeishu, Type: TypeAgent, AgentID: id}}), WithAgentEngine(agentengine.New(controller)))
	req := CreateRequest{Channel: ChannelCSGClaw, Type: TypeAgent, Name: "review", AgentBinding: AgentBindingSpec{Mode: BindingModeReuse, AgentID: id}}
	for i := range 3 {
		p, created, err := svc.CreateWithStatus(t.Context(), req)
		if err != nil || created != (i == 0) || p.ID != "pt-review" || p.Channel != ChannelCSGClaw {
			t.Fatalf("bind %d: %+v %t %v", i, p, created, err)
		}
	}
	req.ID, req.Name = "pt-review-alias", "Review alias"
	if _, created, err := svc.CreateWithStatus(t.Context(), req); err != nil || !created {
		t.Fatalf("explicit alias: %v", err)
	}
	req.ID, req.Name = "", "unmatched"
	if _, created, err := svc.CreateWithStatus(t.Context(), req); err == nil || created {
		t.Fatal("ambiguous identity created a new alias")
	}
	if got := svc.List(ListOptions{AgentID: id}); len(got) != 3 {
		t.Fatalf("unexpected bindings: %+v", got)
	}
}

func TestBindExistingWorkerDuringExecution(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		controller := mustNewAgentService(t)
		svc := NewService(NewMemoryStore(nil), WithAgentEngine(agentengine.New(controller)))
		const id, name = "agent-original", "agent-lookup"
		if _, err := controller.CreateRecord(t.Context(), agent.CreateRequest{Spec: agent.CreateAgentSpec{
			ID: id, Name: name, Role: agent.RoleWorker, RuntimeKind: agent.RuntimeKindCodex, Image: "agent-image:test",
		}}); err != nil {
			t.Fatal(err)
		}
		release, err := controller.LifecycleCoordinator().Execution(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		for _, req := range []CreateRequest{
			{ID: "pt-reuse", Name: "Reuse", AgentBinding: AgentBindingSpec{Mode: BindingModeReuse, AgentID: id}},
			{ID: "pt-alias", Name: "Alias", AgentBinding: AgentBindingSpec{Mode: BindingModeCreate, AgentID: id}},
			{Name: "By display name", AgentBinding: AgentBindingSpec{Mode: BindingModeCreate, AgentID: name}},
			{ID: "pt-reuse", Name: name, AgentBinding: AgentBindingSpec{Mode: BindingModeCreate, AgentID: "agent-requested"}},
		} {
			req.Channel, req.Type = ChannelCSGClaw, TypeAgent
			p, err := svc.Create(ctx, req)
			if err != nil || p.AgentID != id {
				t.Fatalf("bind %s using %q: worker %q, error %v", req.AgentBinding.Mode, req.AgentBinding.AgentID, p.AgentID, err)
			}
		}
		workers, err := svc.agents.List(ctx, agentengine.AgentListOptions{})
		if err != nil || len(workers) != 1 || workers[0].ID != id || workers[0].Spec.Name != name {
			t.Fatalf("unexpected workers after binding: %+v, %v", workers, err)
		}
	})
}

func TestConcurrentCreateWithDifferentWorkerIDs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		engine := enginetest.NewMemoryClient()
		svc := NewService(NewMemoryStore(nil), WithAgentEngine(engine))
		release, err := svc.lockParticipant(t.Context(), ChannelCSGClaw, "pt-qa")
		if err != nil {
			t.Fatal(err)
		}
		results := make(chan Participant, 2)
		for _, id := range []string{"agent-first", "agent-second"} {
			go func() {
				item, err := svc.Create(t.Context(), CreateRequest{
					ID: "pt-qa", Channel: ChannelCSGClaw, Type: TypeAgent, Name: "QA",
					AgentBinding: AgentBindingSpec{Mode: BindingModeCreate, AgentID: id, Agent: &agent.CreateAgentSpec{RuntimeKind: agent.RuntimeKindCodex}},
				})
				if err != nil {
					t.Errorf("create with %s: %v", id, err)
				}
				results <- item
			}()
		}
		synctest.Wait()
		release()
		first, second := <-results, <-results
		workers, err := engine.Agents().List(t.Context(), agentengine.AgentListOptions{})
		if err != nil || len(workers) != 1 || first.AgentID != workers[0].ID || second.AgentID != first.AgentID {
			t.Fatalf("returned %q and %q with workers %+v: %v", first.AgentID, second.AgentID, workers, err)
		}
	})
}

func TestFeishuBindingDuringAgentDeletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		controller := mustNewAgentService(t)
		engine := agentengine.New(controller)
		const id = "agent-qa"
		if _, err := controller.CreateRecord(t.Context(), agent.CreateRequest{Spec: agent.CreateAgentSpec{
			ID: id, Name: "QA", Role: agent.RoleWorker, RuntimeKind: agent.RuntimeKindCodex, Image: "agent-image:test",
		}}); err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Agents().SetArchived(t.Context(), id, true); err != nil {
			t.Fatal(err)
		}
		svc := NewService(NewMemoryStore(nil), WithAgentEngine(engine))
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		deleted := make(chan error, 1)
		err := controller.WithAgentLifecycle(ctx, id, func(lease context.Context) error {
			go func() { _, err := svc.DeleteAgent(ctx, id); deleted <- err }()
			synctest.Wait()
			_, err := svc.Create(lease, CreateRequest{
				ID: "pt-qa", Channel: ChannelFeishu, Type: TypeAgent, Name: "QA",
				ChannelUser:      ChannelUserSpec{Kind: ChannelUserKindAppID},
				ChannelAppConfig: map[string]any{"app_id": "test-app", "app_secret": "test-secret"},
				AgentBinding:     AgentBindingSpec{Mode: BindingModeReuse, AgentID: id},
			})
			return err
		})
		if err != nil {
			t.Fatalf("Feishu binding under lifecycle lease: %v", err)
		}
		if err := <-deleted; err != nil {
			t.Fatalf("delete after binding: %v", err)
		}
		if _, ok := svc.Get(ChannelFeishu, "pt-qa"); ok {
			t.Fatal("deleted worker still has a Feishu participant")
		}
	})
}

func TestRepairDanglingCSGClawAgentParticipantsRemovesParticipantShells(t *testing.T) {
	agentSvc := mustNewAgentService(t)
	if _, err := agentSvc.CreateRecord(context.Background(), agent.CreateRequest{
		Spec: agent.CreateAgentSpec{
			ID:          "agent-qa",
			Name:        "qa",
			Role:        agent.RoleWorker,
			RuntimeKind: agent.RuntimeKindCodex,
			Image:       "agent-image:test",
		},
	}); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	imSvc := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: im.AdminUserID,
		Users: []im.User{
			{ID: im.AdminUserID, Name: "admin", Role: "admin"},
			{ID: "user-gitlab-worker", Name: "gitlab-worker", Role: "worker"},
			{ID: "user-stale-worker", Name: "stale-worker", Role: "worker", AgentState: "deleted"},
			{ID: "user-qa", Name: "qa", Role: "worker"},
			{ID: im.ManagerUserID, Name: agent.ManagerName, Role: agent.RoleManager},
		},
	})
	store := NewMemoryStore([]Participant{
		{
			ID:              "pt-gitlab-worker",
			Channel:         ChannelCSGClaw,
			Type:            TypeAgent,
			Name:            "gitlab-worker",
			ChannelUserRef:  "user-gitlab-worker",
			ChannelUserKind: ChannelUserKindLocalUserID,
		},
		{
			ID:              "pt-stale-worker",
			Channel:         ChannelCSGClaw,
			Type:            TypeAgent,
			Name:            "stale-worker",
			ChannelUserRef:  "user-stale-worker",
			ChannelUserKind: ChannelUserKindLocalUserID,
			AgentID:         "agent-stale-worker",
		},
		{
			ID:              "pt-qa",
			Channel:         ChannelCSGClaw,
			Type:            TypeAgent,
			Name:            "qa",
			ChannelUserRef:  "user-qa",
			ChannelUserKind: ChannelUserKindLocalUserID,
			AgentID:         "agent-qa",
		},
		{
			ID:              agent.ManagerParticipantID,
			Channel:         ChannelCSGClaw,
			Type:            TypeAgent,
			Name:            agent.ManagerName,
			ChannelUserRef:  im.ManagerUserID,
			ChannelUserKind: ChannelUserKindLocalUserID,
		},
	})
	svc := NewService(store, WithAgentEngine(agentengine.New(agentSvc)), WithIMService(imSvc))

	deleted, err := svc.RepairDanglingCSGClawAgentParticipants()
	if err != nil {
		t.Fatalf("RepairDanglingCSGClawAgentParticipants() error = %v", err)
	}
	if len(deleted) != 2 {
		t.Fatalf("deleted = %+v, want two dangling worker shells", deleted)
	}
	for _, id := range []string{"pt-gitlab-worker", "pt-stale-worker"} {
		if _, ok := store.Get(ChannelCSGClaw, id); ok {
			t.Fatalf("participant %q still exists after repair", id)
		}
	}
	if _, ok := store.Get(ChannelCSGClaw, "pt-qa"); !ok {
		t.Fatal("valid worker participant was deleted")
	}
	if _, ok := store.Get(ChannelCSGClaw, agent.ManagerParticipantID); !ok {
		t.Fatal("manager participant was deleted")
	}
	for _, id := range []string{"user-gitlab-worker", "user-stale-worker"} {
		if user, ok := imSvc.User(id); !ok || user.AgentState != "deleted" {
			t.Fatalf("user %q must remain as deleted history attribution", id)
		}
	}
	if _, ok := imSvc.User("user-qa"); !ok {
		t.Fatal("valid worker user was deleted")
	}
	if _, ok := imSvc.User(im.ManagerUserID); !ok {
		t.Fatal("manager user was deleted")
	}
	_, err = svc.Create(t.Context(), CreateRequest{
		ID: "pt-stale-worker", Name: "stale-worker", Channel: ChannelCSGClaw, Type: TypeAgent,
		AgentBinding: AgentBindingSpec{Mode: BindingModeCreate, AgentID: "agent-stale-worker"},
	})
	if !errors.Is(err, im.ErrAgentIdentityDeleted) {
		t.Fatalf("retry after intentional deletion: %v", err)
	}

}

func TestRepairDanglingCSGClawAgentParticipantsRequiresIMService(t *testing.T) {
	agentSvc := mustNewAgentService(t)
	store := NewMemoryStore([]Participant{
		{
			ID:              "pt-dev",
			Channel:         ChannelCSGClaw,
			Type:            TypeAgent,
			Name:            "dev",
			ChannelUserRef:  "user-dev",
			ChannelUserKind: ChannelUserKindLocalUserID,
			AgentID:         "agent-dev",
			LifecycleStatus: LifecycleStatusActive,
			Mentionable:     true,
		},
	})
	svc := NewService(store, WithAgentEngine(agentengine.New(agentSvc)))

	deleted, err := svc.RepairDanglingCSGClawAgentParticipants()
	if err != nil {
		t.Fatalf("RepairDanglingCSGClawAgentParticipants() error = %v", err)
	}
	if len(deleted) != 0 {
		t.Fatalf("deleted = %+v, want no cleanup without IM service", deleted)
	}
	if _, ok := store.Get(ChannelCSGClaw, "pt-dev"); !ok {
		t.Fatal("participant was deleted without an IM service")
	}
}

func TestRepairDanglingCSGClawAgentParticipantsPreservesStateOnEngineFailure(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
	}{
		{name: "untyped outage", err: errors.New("temporary engine outage")},
		{name: "typed unavailable", err: &agentengine.TurnError{Code: agentengine.ErrorAgentUnavailable, Message: "agent backend unavailable"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := NewMemoryStore([]Participant{{
				ID: "pt-qa", Channel: ChannelCSGClaw, Type: TypeAgent, Name: "qa",
				ChannelUserRef: "user-qa", ChannelUserKind: ChannelUserKindLocalUserID, AgentID: "agent-qa",
			}})
			imSvc := im.NewServiceFromBootstrap(im.Bootstrap{Users: []im.User{{ID: "user-qa", Name: "qa"}}})
			base := enginetest.NewMemoryClient()
			svc := NewService(store, WithIMService(imSvc))
			svc.agents = repairGetErrorAgents{AgentInterface: base.Agents(), err: test.err}

			deleted, err := svc.RepairDanglingCSGClawAgentParticipants()
			if err == nil {
				t.Fatalf("RepairDanglingCSGClawAgentParticipants() = %+v, nil, want operational error", deleted)
			}
			if len(deleted) != 0 {
				t.Fatalf("deleted = %+v, want no deletion on Engine failure", deleted)
			}
			if _, ok := store.Get(ChannelCSGClaw, "pt-qa"); !ok {
				t.Fatal("participant was deleted on Engine failure")
			}
			if _, ok := imSvc.User("user-qa"); !ok {
				t.Fatal("local user was deleted on Engine failure")
			}
		})
	}
}

func TestCreateFeishuBotParticipantStoresChannelAppConfigWithoutOpenID(t *testing.T) {
	svc := NewService(NewMemoryStore(nil))

	created, err := svc.Create(context.Background(), CreateRequest{
		ID:      "dev",
		Channel: ChannelFeishu,
		Type:    TypeAgent,
		Name:    "Dev",
		ChannelUser: ChannelUserSpec{
			Kind: ChannelUserKindAppID,
		},
		ChannelAppConfig: map[string]any{
			"app_id":     "cli_dev",
			"app_secret": "dev-secret",
		},
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if created.ChannelUserRef != "" || created.ChannelUserKind != ChannelUserKindAppID {
		t.Fatalf("created channel user = %+v, want app_id identity without open_id", created)
	}
	if got, want := created.ChannelAppConfig["app_id"], "cli_dev"; got != want {
		t.Fatalf("channel_app_config.app_id = %#v, want %q", got, want)
	}
	if got, want := created.ChannelAppConfig["app_secret"], "dev-secret"; got != want {
		t.Fatalf("channel_app_config.app_secret = %#v, want %q", got, want)
	}
}

func TestUpdateFeishuBotParticipantChannelAppConfig(t *testing.T) {
	svc := NewService(NewMemoryStore(nil))
	if _, err := svc.Create(context.Background(), CreateRequest{
		ID:      "dev",
		Channel: ChannelFeishu,
		Type:    TypeAgent,
		Name:    "Dev",
		ChannelUser: ChannelUserSpec{
			Kind: ChannelUserKindAppID,
		},
		ChannelAppConfig: map[string]any{
			"app_id":     "cli_old",
			"app_secret": "old-secret",
		},
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	updated, ok, err := svc.Update(context.Background(), ChannelFeishu, "dev", UpdateRequest{
		ChannelAppConfig: map[string]any{
			"app_id":     "cli_new",
			"app_secret": "new-secret",
		},
	})
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if !ok {
		t.Fatal("Update() ok = false, want true")
	}
	if got, want := updated.ChannelAppConfig["app_id"], "cli_new"; got != want {
		t.Fatalf("updated channel_app_config.app_id = %#v, want %q", got, want)
	}
	if got, want := updated.ChannelAppConfig["app_secret"], "new-secret"; got != want {
		t.Fatalf("updated channel_app_config.app_secret = %#v, want %q", got, want)
	}
}

func TestEnsureBootstrapAdminCreatesHumanParticipantWithoutAgent(t *testing.T) {
	imSvc := im.NewService()
	store := NewMemoryStore(nil)
	svc := NewService(store, WithIMService(imSvc))

	created, err := svc.EnsureBootstrapAdmin(context.Background())
	if err != nil {
		t.Fatalf("EnsureBootstrapAdmin() error = %v", err)
	}

	if created.ID != bootstrapAdminParticipantID {
		t.Fatalf("participant ID = %q, want %q", created.ID, bootstrapAdminParticipantID)
	}
	if created.Type != TypeHuman {
		t.Fatalf("participant type = %q, want %q", created.Type, TypeHuman)
	}
	if created.AgentID != "" {
		t.Fatalf("agent ID = %q, want empty for human admin", created.AgentID)
	}
	if created.ChannelUserRef != im.AdminUserID {
		t.Fatalf("channel user ref = %q, want %q", created.ChannelUserRef, im.AdminUserID)
	}
	if created.ChannelUserKind != ChannelUserKindLocalUserID {
		t.Fatalf("channel user kind = %q, want %q", created.ChannelUserKind, ChannelUserKindLocalUserID)
	}
	if !created.Mentionable {
		t.Fatal("admin participant Mentionable = false, want true")
	}
	if created.Avatar != "" {
		t.Fatalf("admin participant avatar = %q, want empty", created.Avatar)
	}
	if _, ok := store.Get(ChannelCSGClaw, bootstrapAdminParticipantID); !ok {
		t.Fatal("store missing admin participant")
	}
	if user, ok := imSvc.User(im.AdminUserID); !ok || user.ID != im.AdminUserID || user.Name != "admin" || user.Role != "admin" || user.Avatar == "" {
		t.Fatalf("admin channel user = %+v, ok=%v; want local admin user", user, ok)
	}
}

func TestEnsureBootstrapAdminRenamesLegacyAdminParticipant(t *testing.T) {
	imSvc := im.NewService()
	createdAt := time.Date(2026, 6, 9, 10, 5, 0, 0, time.UTC)
	store := NewMemoryStore([]Participant{{
		ID:              "u-admin",
		Channel:         ChannelCSGClaw,
		Type:            TypeHuman,
		Name:            "Local-Admin",
		Avatar:          "avatar.png",
		ChannelUserRef:  "u-admin",
		ChannelUserKind: ChannelUserKindLocalUserID,
		AgentID:         "u-admin",
		LifecycleStatus: LifecycleStatusActive,
		Mentionable:     true,
		Metadata:        map[string]any{"legacy": "kept"},
		CreatedAt:       createdAt,
		UpdatedAt:       createdAt,
	}})
	svc := NewService(store, WithIMService(imSvc))

	created, err := svc.EnsureBootstrapAdmin(context.Background())
	if err != nil {
		t.Fatalf("EnsureBootstrapAdmin() error = %v", err)
	}

	if created.ID != bootstrapAdminParticipantID || created.Type != TypeHuman {
		t.Fatalf("admin participant = %+v, want human participant %q", created, bootstrapAdminParticipantID)
	}
	if created.AgentID != "" {
		t.Fatalf("agent ID = %q, want empty after admin migration", created.AgentID)
	}
	if created.ChannelUserRef != im.AdminUserID {
		t.Fatalf("channel user ref = %q, want %q", created.ChannelUserRef, im.AdminUserID)
	}
	if !created.CreatedAt.Equal(createdAt) || created.Avatar != "" || created.Metadata["legacy"] != "kept" {
		t.Fatalf("admin participant did not preserve legacy fields: %+v", created)
	}
	if _, ok := store.Get(ChannelCSGClaw, "u-admin"); ok {
		t.Fatal("legacy admin participant u-admin was not deleted")
	}
}

func TestUpdateHumanParticipantAvatarIgnored(t *testing.T) {
	imSvc := im.NewService()
	store := NewMemoryStore(nil)
	svc := NewService(store, WithIMService(imSvc))
	if _, err := svc.EnsureBootstrapAdmin(context.Background()); err != nil {
		t.Fatalf("EnsureBootstrapAdmin() error = %v", err)
	}

	avatar := "avatar/cartoon-2.png"
	updated, ok, err := svc.Update(context.Background(), ChannelCSGClaw, im.AdminUserID, UpdateRequest{
		Avatar: &avatar,
	})
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if !ok {
		t.Fatal("Update() ok = false, want true")
	}
	if updated.Avatar != "" {
		t.Fatalf("participant avatar = %q, want empty", updated.Avatar)
	}
	if user, ok := imSvc.User(im.AdminUserID); !ok || user.Avatar == avatar {
		t.Fatalf("admin channel user = %+v, ok=%v; want participant avatar update ignored", user, ok)
	}
}

func TestEnsureBootstrapManagerUsesDefaultParticipantIDSeparateFromAgentID(t *testing.T) {
	agentSvc := mustNewManagerAgentService(t)
	imSvc := im.NewService()
	store := NewMemoryStore(nil)
	svc := NewService(store, WithAgentEngine(agentengine.New(agentSvc)), WithIMService(imSvc))

	created, err := svc.EnsureBootstrapManager(context.Background())
	if err != nil {
		t.Fatalf("EnsureBootstrapManager() error = %v", err)
	}

	if created.ID != agent.ManagerParticipantID {
		t.Fatalf("participant ID = %q, want %q", created.ID, agent.ManagerParticipantID)
	}
	if created.AgentID != agent.ManagerUserID {
		t.Fatalf("agent ID = %q, want %q", created.AgentID, agent.ManagerUserID)
	}
	if created.ChannelUserRef != im.ManagerUserID {
		t.Fatalf("channel user ref = %q, want %q", created.ChannelUserRef, im.ManagerUserID)
	}
	if created.Avatar != "" {
		t.Fatalf("manager participant avatar = %q, want empty", created.Avatar)
	}
	if user, ok := imSvc.User(im.ManagerUserID); !ok || user.ID != im.ManagerUserID || user.Avatar == "" {
		t.Fatalf("manager channel user = %+v, ok=%v; want local user %q", user, ok, im.ManagerUserID)
	}
	if manager, ok := agentSvc.Agent(agent.ManagerUserID); !ok || manager.Avatar != assets.DefaultManagerAvatar {
		t.Fatalf("manager agent = %+v, ok=%v; want default avatar %q", manager, ok, assets.DefaultManagerAvatar)
	}
	if _, ok := store.Get(ChannelCSGClaw, agent.ManagerParticipantID); !ok {
		t.Fatalf("store missing manager participant %q", agent.ManagerParticipantID)
	}
	if _, ok := store.Get(ChannelCSGClaw, agent.ManagerUserID); ok {
		t.Fatalf("store still has manager participant under agent ID %q", agent.ManagerUserID)
	}
}

func TestEnsureBootstrapManagerRenamesLegacyManagerParticipant(t *testing.T) {
	agentSvc := mustNewManagerAgentService(t)
	imSvc := im.NewService()
	createdAt := time.Date(2026, 6, 4, 14, 0, 7, 0, time.UTC)
	store := NewMemoryStore([]Participant{{
		ID:              agent.ManagerUserID,
		Channel:         ChannelCSGClaw,
		Type:            TypeAgent,
		Name:            "manager",
		Avatar:          "avatar.png",
		ChannelUserRef:  agent.ManagerUserID,
		ChannelUserKind: ChannelUserKindLocalUserID,
		AgentID:         agent.ManagerUserID,
		LifecycleStatus: LifecycleStatusActive,
		Mentionable:     true,
		Metadata:        map[string]any{"legacy": "kept"},
		CreatedAt:       createdAt,
		UpdatedAt:       createdAt,
	}})
	svc := NewService(store, WithAgentEngine(agentengine.New(agentSvc)), WithIMService(imSvc))

	created, err := svc.EnsureBootstrapManager(context.Background())
	if err != nil {
		t.Fatalf("EnsureBootstrapManager() error = %v", err)
	}

	if created.ID != agent.ManagerParticipantID || created.AgentID != agent.ManagerUserID {
		t.Fatalf("manager participant = %+v, want id %q bound to agent %q", created, agent.ManagerParticipantID, agent.ManagerUserID)
	}
	if !created.CreatedAt.Equal(createdAt) || created.Avatar != "" || created.Metadata["legacy"] != "kept" {
		t.Fatalf("manager participant did not preserve legacy fields: %+v", created)
	}
	if _, ok := store.Get(ChannelCSGClaw, agent.ManagerUserID); ok {
		t.Fatalf("legacy manager participant %q was not deleted", agent.ManagerUserID)
	}
}

func TestEnsureBootstrapManagerDeletesMisspelledManagerParticipant(t *testing.T) {
	agentSvc := mustNewManagerAgentService(t)
	imSvc := im.NewService()
	createdAt := time.Date(2026, 6, 4, 14, 0, 7, 0, time.UTC)
	legacyID := "man" + "ger"
	store := NewMemoryStore([]Participant{{
		ID:              legacyID,
		Channel:         ChannelCSGClaw,
		Type:            TypeAgent,
		Name:            "manager",
		Avatar:          "avatar.png",
		ChannelUserRef:  legacyID,
		ChannelUserKind: ChannelUserKindLocalUserID,
		AgentID:         agent.ManagerUserID,
		LifecycleStatus: LifecycleStatusActive,
		Mentionable:     true,
		Metadata:        map[string]any{"legacy": "kept"},
		CreatedAt:       createdAt,
		UpdatedAt:       createdAt,
	}})
	svc := NewService(store, WithAgentEngine(agentengine.New(agentSvc)), WithIMService(imSvc))

	created, err := svc.EnsureBootstrapManager(context.Background())
	if err != nil {
		t.Fatalf("EnsureBootstrapManager() error = %v", err)
	}

	if created.ID != agent.ManagerParticipantID || created.ChannelUserRef != im.ManagerUserID || created.AgentID != agent.ManagerUserID {
		t.Fatalf("manager participant = %+v, want manager participant bound to %q", created, agent.ManagerUserID)
	}
	if !created.CreatedAt.Equal(createdAt) || created.Avatar != "" || created.Metadata["legacy"] != "kept" {
		t.Fatalf("manager participant did not preserve legacy fields: %+v", created)
	}
	if _, ok := store.Get(ChannelCSGClaw, legacyID); ok {
		t.Fatalf("legacy manager participant %q was not deleted", legacyID)
	}
}

func TestDeleteParticipantDoesNotDeleteAgentByDefault(t *testing.T) {
	agentSvc := mustNewAgentService(t)
	svc := NewService(NewMemoryStore(nil), WithAgentEngine(agentengine.New(agentSvc)), WithIMService(im.NewService()))
	if _, err := agentSvc.CreateRecord(context.Background(), agent.CreateRequest{
		Spec: agent.CreateAgentSpec{
			ID:          "u-qa",
			Name:        "QA-Runtime",
			Role:        agent.RoleWorker,
			RuntimeKind: agent.RuntimeKindCodex,
			Image:       "agent-image:test",
		},
	}); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	if _, err := svc.Create(context.Background(), CreateRequest{
		ID:      "qa",
		Channel: ChannelCSGClaw,
		Type:    TypeAgent,
		Name:    "QA",
		ChannelUser: ChannelUserSpec{
			Ref:  "u-qa",
			Kind: ChannelUserKindLocalUserID,
		},
		AgentBinding: AgentBindingSpec{
			Mode:    BindingModeReuse,
			AgentID: "u-qa",
		},
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if _, ok, err := svc.Delete(context.Background(), ChannelCSGClaw, "qa", DeleteOptions{}); err != nil || !ok {
		t.Fatalf("Delete() ok=%v error=%v, want ok", ok, err)
	}
	if _, ok := svc.Get(ChannelCSGClaw, "qa"); ok {
		t.Fatal("participant csgclaw:qa still exists after delete")
	}
	if _, ok := agentSvc.Agent("u-qa"); !ok {
		t.Fatal("agent u-qa was deleted by default participant delete")
	}
}

func TestDeleteNotificationParticipantRemovesLocalUserAndDirectRoom(t *testing.T) {
	imSvc := im.NewService()
	svc := NewService(NewMemoryStore(nil), WithIMService(imSvc))
	created, err := svc.Create(context.Background(), CreateRequest{
		ID:      "alerts",
		Channel: ChannelCSGClaw,
		Type:    TypeNotification,
		Name:    "Alerts",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	roomIDs := imSvc.RoomIDsForMember(created.ChannelUserRef)
	if len(roomIDs) != 1 {
		t.Fatalf("notification direct rooms = %v, want one", roomIDs)
	}

	if _, ok, err := svc.Delete(context.Background(), ChannelCSGClaw, created.ID, DeleteOptions{}); err != nil || !ok {
		t.Fatalf("Delete() ok=%v error=%v, want ok", ok, err)
	}
	if _, ok := svc.Get(ChannelCSGClaw, created.ID); ok {
		t.Fatalf("participant %s still exists after delete", created.ID)
	}
	if _, ok := imSvc.User(created.ChannelUserRef); ok {
		t.Fatalf("local user %s still exists after notification participant delete", created.ChannelUserRef)
	}
	if _, ok := imSvc.Room(roomIDs[0]); ok {
		t.Fatalf("direct room %s still exists after notification participant delete", roomIDs[0])
	}
}

func TestDeleteParticipantRejectsAgentCleanupWhenStillReferenced(t *testing.T) {
	agentSvc := mustNewAgentService(t)
	svc := NewService(NewMemoryStore(nil), WithAgentEngine(agentengine.New(agentSvc)), WithIMService(im.NewService()))
	if _, err := agentSvc.CreateRecord(context.Background(), agent.CreateRequest{
		Spec: agent.CreateAgentSpec{
			ID:          "u-qa",
			Name:        "QA-Runtime",
			Role:        agent.RoleWorker,
			RuntimeKind: agent.RuntimeKindCodex,
			Image:       "agent-image:test",
		},
	}); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	for _, req := range []CreateRequest{
		{
			ID:      "qa",
			Channel: ChannelCSGClaw,
			Type:    TypeAgent,
			Name:    "QA",
			ChannelUser: ChannelUserSpec{
				Ref:  "u-qa",
				Kind: ChannelUserKindLocalUserID,
			},
			AgentBinding: AgentBindingSpec{
				Mode:    BindingModeReuse,
				AgentID: "u-qa",
			},
		},
		{
			ID:            "test",
			Channel:       ChannelFeishu,
			Type:          TypeAgent,
			Name:          "QA Feishu",
			ChannelAppRef: "cli_xxx",
			ChannelUser: ChannelUserSpec{
				Ref:  "ou_xxx",
				Kind: ChannelUserKindOpenID,
			},
			AgentBinding: AgentBindingSpec{
				Mode:    BindingModeReuse,
				AgentID: "u-qa",
			},
		},
	} {
		if _, err := svc.Create(context.Background(), req); err != nil {
			t.Fatalf("Create(%s:%s) error = %v", req.Channel, req.ID, err)
		}
	}

	_, ok, err := svc.Delete(context.Background(), ChannelCSGClaw, "qa", DeleteOptions{DeleteAgent: DeleteAgentIfUnreferenced})
	if err == nil {
		t.Fatal("Delete(delete_agent=if_unreferenced) error = nil, want referenced-agent error")
	}
	if ok {
		t.Fatal("Delete(delete_agent=if_unreferenced) ok = true, want false when cleanup is rejected")
	}
	if _, exists := svc.Get(ChannelCSGClaw, "qa"); !exists {
		t.Fatal("participant csgclaw:qa was deleted despite referenced-agent rejection")
	}
	if _, exists := agentSvc.Agent("u-qa"); !exists {
		t.Fatal("agent u-qa was deleted despite referenced-agent rejection")
	}
}

func TestDeleteParticipantAgentCleanupKeepsSharedCSGClawUser(t *testing.T) {
	agentSvc := mustNewAgentService(t)
	imSvc := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "u-admin",
		Users: []im.User{
			{ID: "u-admin", Name: "admin"},
			{ID: "u-qa", Name: "QA"},
		},
	})
	svc := NewService(NewMemoryStore(nil), WithAgentEngine(agentengine.New(agentSvc)), WithIMService(imSvc))
	if _, err := agentSvc.CreateRecord(context.Background(), agent.CreateRequest{
		Spec: agent.CreateAgentSpec{
			ID:          "u-qa",
			Name:        "QA-Runtime",
			Role:        agent.RoleWorker,
			RuntimeKind: agent.RuntimeKindCodex,
			Image:       "agent-image:test",
		},
	}); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	for _, req := range []CreateRequest{
		{
			ID:      "qa",
			Channel: ChannelCSGClaw,
			Type:    TypeAgent,
			Name:    "QA",
			ChannelUser: ChannelUserSpec{
				Ref:  "u-qa",
				Kind: ChannelUserKindLocalUserID,
			},
			AgentBinding: AgentBindingSpec{
				Mode:    BindingModeReuse,
				AgentID: "u-qa",
			},
		},
		{
			ID:      "qa-human-ref",
			Channel: ChannelCSGClaw,
			Type:    TypeHuman,
			Name:    "QA-Human-Ref",
			ChannelUser: ChannelUserSpec{
				Ref:  "u-qa",
				Kind: ChannelUserKindLocalUserID,
			},
		},
	} {
		if _, err := svc.Create(context.Background(), req); err != nil {
			t.Fatalf("Create(%s) error = %v", req.ID, err)
		}
	}

	if _, err := agentSvc.SetArchived(context.Background(), "u-qa", true); err != nil {
		t.Fatalf("archive: %v", err)
	}
	if _, ok, err := svc.Delete(context.Background(), ChannelCSGClaw, "qa", DeleteOptions{DeleteAgent: DeleteAgentIfUnreferenced}); err != nil || !ok {
		t.Fatalf("Delete() ok=%v error=%v, want ok", ok, err)
	}
	if _, exists := agentSvc.Agent("u-qa"); exists {
		t.Fatal("agent u-qa still exists after cleanup")
	}
	if _, exists := imSvc.User("u-qa"); !exists {
		t.Fatal("shared user u-qa was deleted despite another participant reference")
	}
}

func TestCreateHumanParticipantRejectsCreateAgentBinding(t *testing.T) {
	svc := NewService(NewMemoryStore(nil))

	_, err := svc.Create(context.Background(), CreateRequest{
		ID:      "alice",
		Channel: ChannelCSGClaw,
		Type:    TypeHuman,
		Name:    "Alice",
		AgentBinding: AgentBindingSpec{
			Mode: BindingModeCreate,
		},
	})
	if err == nil {
		t.Fatal("Create() error = nil, want validation error")
	}
}

func mustNewAgentService(t *testing.T) *agent.Controller {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Cleanup(agent.TestOnlySetSandboxProvider(sandboxtest.NewProvider()))

	svc, err := agent.NewController(
		config.ModelConfig{
			Provider: config.ProviderLLMAPI,
			BaseURL:  "http://127.0.0.1:4000",
			APIKey:   "sk-test",
			ModelID:  "model-1",
		},
		config.ServerConfig{},
		"manager-image:test",
		"",
		agent.WithRuntime(testRuntime{kind: agent.RuntimeKindCodex}),
	)
	if err != nil {
		t.Fatalf("agent.NewService() error = %v", err)
	}
	return svc
}

func mustNewManagerAgentService(t *testing.T) *agent.Controller {
	t.Helper()
	svc := mustNewAgentService(t)
	agent.SetTestHooks(
		func(_ *agent.Controller, _ string) (sandbox.Runtime, error) {
			return sandboxtest.NewRuntime(), nil
		},
		func(_ *agent.Controller, _ context.Context, _ sandbox.Runtime, _, name, _ string, _ agent.AgentProfile) (sandbox.Instance, sandbox.Info, error) {
			info := sandbox.Info{
				ID:        "box-" + name,
				Name:      name,
				State:     sandbox.StateRunning,
				CreatedAt: time.Date(2026, 6, 4, 14, 0, 7, 0, time.UTC),
			}
			return sandboxtest.NewInstance(info), info, nil
		},
	)
	t.Cleanup(agent.ResetTestHooks)
	return svc
}

type testRuntime struct {
	kind string
}

func (r testRuntime) Kind() string {
	return r.kind
}

func (testRuntime) Layout(agentHome string) agentruntime.Layout {
	return agentruntime.Layout{
		WorkspaceRoot: agentHome,
		SkillsRoot:    filepath.Join(agentHome, "skills"),
	}
}

func (testRuntime) New(_ context.Context, spec agentruntime.Spec) (agentruntime.Handle, error) {
	return agentruntime.Handle{RuntimeID: spec.RuntimeID, HandleID: spec.AgentID}, nil
}

func (testRuntime) Start(context.Context, agentruntime.Handle) (agentruntime.State, error) {
	return agentruntime.StateRunning, nil
}

func (testRuntime) Stop(context.Context, agentruntime.Handle) (agentruntime.State, error) {
	return agentruntime.StateStopped, nil
}

func (testRuntime) Delete(context.Context, agentruntime.Handle) error {
	return nil
}

func (testRuntime) State(context.Context, agentruntime.Handle) (agentruntime.State, error) {
	return agentruntime.StateRunning, nil
}

func (testRuntime) Info(context.Context, agentruntime.Handle) (agentruntime.Info, error) {
	return agentruntime.Info{State: agentruntime.StateRunning, CreatedAt: time.Now().UTC()}, nil
}

func (testRuntime) ValidateMCPServers(_ context.Context, current agentruntime.MCPServersSnapshot) error {
	return mcpschema.ValidateMCPServers(current.Servers)
}

func (testRuntime) MCPServersRestartRequired(change agentruntime.MCPServersChange) (bool, error) {
	return agentruntime.MCPServersNeedsRestart(change.Previous.Servers, change.Current.Servers)
}

func TestParticipantBindingAutoProfileOverridesTemplate(t *testing.T) {
	controller := mustNewAgentService(t)
	controller.Models().SetLLMConfig(config.LLMConfig{Default: "remote.auto", Providers: map[string]config.ProviderConfig{
		"remote": {Status: "connected", BaseURL: "https://gateway.example/v1", APIKey: "test-key", Models: []string{"auto"}},
	}})
	defer controller.Close()
	root := t.TempDir()
	_, err := hub.NewLocalStore(root).Publish(t.Context(), hub.PublishSpec{
		ID: "worker", Name: "worker", RuntimeKind: agent.RuntimeKindCodex,
		ModelConfig:  &apitypes.TemplateModelConfig{ModelID: "auto", AutoProfile: "quick"},
		WorkspaceRef: hub.WorkspaceRef{Kind: hub.WorkspaceKindDir, Path: t.TempDir()},
	})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := hub.NewService(config.HubConfig{DefaultRegistry: "local", Registries: []config.HubRegistryConfig{{Name: "local", Kind: hub.RegistryKindLocal, Path: root, Enabled: true}}}, hub.DefaultStoreFactory)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(NewMemoryStore(nil), WithAgentEngine(agentengine.New(controller)), WithIMService(im.NewService()))
	bound, err := svc.Create(t.Context(), CreateRequest{
		ID: "worker", Name: "worker", Channel: ChannelCSGClaw, Type: TypeAgent, AgentHubService: registry,
		AgentBinding: AgentBindingSpec{Mode: BindingModeCreate, Agent: &agent.CreateAgentSpec{FromTemplate: "local.worker", AgentProfile: agent.AgentProfile{AutoProfile: "quality"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	item, ok := controller.Agent(bound.AgentID)
	if !ok || item.AgentProfile.ModelID != "auto" || item.AgentProfile.AutoProfile != "quality" {
		t.Fatalf("bound worker model = %s/%s", item.AgentProfile.ModelID, item.AgentProfile.AutoProfile)
	}
}
