package feishu

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"csgclaw/internal/im"
)

func TestFeishuServiceDoesNotPersistState(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "channels", "feishu", "state.json")
	svc := NewService()

	if _, err := svc.CreateUser(CreateUserRequest{ID: "fsu-alice", Name: "Alice"}); err != nil {
		t.Fatalf("CreateUser() error = %v", err)
	}

	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("state.json exists after Feishu operation; stat error = %v", err)
	}
}

func TestFeishuServiceInitializesMessageBus(t *testing.T) {
	svc := NewService()

	if svc.MessageBus() == nil {
		t.Fatal("MessageBus() = nil, want initialized bus")
	}
}

func TestFeishuResponseDataSerializesFailureDetails(t *testing.T) {
	got := feishuResponseData(map[string]any{
		"invalid_id_list":          []string{"cli_bad"},
		"not_existed_id_list":      []string{"cli_missing"},
		"pending_approval_id_list": []string{"cli_pending"},
	})

	for _, want := range []string{"invalid_id_list", "cli_bad", "not_existed_id_list", "cli_missing", "pending_approval_id_list", "cli_pending"} {
		if !strings.Contains(got, want) {
			t.Fatalf("feishuResponseData() = %q, want substring %q", got, want)
		}
	}
}

func TestFeishuResponseBodySerializesErrorDetails(t *testing.T) {
	got := feishuResponseBody([]byte(`{
		"code": 2200,
		"msg": "Internal Error",
		"error": {
			"log_id": "log_123",
			"troubleshooter": "https://open.feishu.cn/search?log_id=log_123"
		}
	}`))

	for _, want := range []string{"Internal Error", "log_123", "troubleshooter"} {
		if !strings.Contains(got, want) {
			t.Fatalf("feishuResponseBody() = %q, want substring %q", got, want)
		}
	}
}

func testBotInfoResolver(t *testing.T, openIDsByAppID map[string]string) func(context.Context, AppConfig) (BotInfo, error) {
	t.Helper()
	return func(_ context.Context, app AppConfig) (BotInfo, error) {
		openID, ok := openIDsByAppID[app.AppID]
		if !ok {
			t.Fatalf("unexpected app_id %q", app.AppID)
		}
		return BotInfo{OpenID: openID}, nil
	}
}

type testFeishuConfigProvider struct {
	bots           map[string]AppConfig
	agentBots      map[string]string
	mentionOpenIDs map[string]string
	adminOpenID    string
}

func (p testFeishuConfigProvider) BotConfig(participantID string) (AppConfig, bool) {
	app, ok := p.bots[strings.TrimSpace(participantID)]
	return app, ok
}

func (p testFeishuConfigProvider) BotConfigForAgent(agentID string) (string, AppConfig, bool) {
	participantID := strings.TrimSpace(p.agentBots[strings.TrimSpace(agentID)])
	app, ok := p.bots[participantID]
	return participantID, app, participantID != "" && ok
}

func (p testFeishuConfigProvider) DefaultAdminOpenID() (string, bool) {
	openID := strings.TrimSpace(p.adminOpenID)
	return openID, openID != ""
}

func (p testFeishuConfigProvider) MentionOpenID(participantID string) (string, bool) {
	openID, ok := p.mentionOpenIDs[strings.TrimSpace(participantID)]
	return openID, ok
}

func (p testFeishuConfigProvider) Snapshot() Snapshot {
	return Snapshot{AdminOpenID: p.adminOpenID, Bots: p.bots}
}

func TestFeishuServiceKeepsNamedAppConfigs(t *testing.T) {
	svc := NewService(map[string]AppConfig{
		"agent-manager": {
			AppID:       "cli_manager",
			AppSecret:   "manager-secret",
			AdminOpenID: "ou_admin",
		},
		"dev": {
			AppID:     "cli_dev",
			AppSecret: "dev-secret",
		},
	})

	apps := svc.AppConfigs()
	if got, want := apps["agent-manager"].AppID, "cli_manager"; got != want {
		t.Fatalf("manager app_id = %q, want %q", got, want)
	}
	if got, want := apps["agent-manager"].AdminOpenID, "ou_admin"; got != want {
		t.Fatalf("manager admin_open_id = %q, want %q", got, want)
	}
	if got, want := apps["dev"].AppSecret, "dev-secret"; got != want {
		t.Fatalf("dev app_secret = %q, want %q", got, want)
	}

	apps["agent-manager"] = AppConfig{AppID: "mutated"}
	if got, want := svc.AppConfigs()["agent-manager"].AppID, "cli_manager"; got != want {
		t.Fatalf("manager app_id after caller mutation = %q, want %q", got, want)
	}
}

func TestFeishuListUsersUsesConfiguredAppsAndOpenIDs(t *testing.T) {
	svc := NewServiceWithBotOpenIDResolver(
		map[string]AppConfig{
			"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret"},
			"u-dev":         {AppID: "cli_dev", AppSecret: "dev-secret"},
		},
		func(_ context.Context, app AppConfig) (BotInfo, error) {
			switch app.AppID {
			case "cli_manager":
				return BotInfo{OpenID: "ou_manager"}, nil
			case "cli_dev":
				return BotInfo{OpenID: "ou_dev"}, nil
			default:
				return BotInfo{}, nil
			}
		},
	)

	users := svc.ListUsers()
	if len(users) != 2 {
		t.Fatalf("len(ListUsers()) = %d, want 2", len(users))
	}
	if got, want := users[0].ID, "ou_manager"; got != want {
		t.Fatalf("users[0].ID = %q, want %q", got, want)
	}
	if got, want := users[0].Name, "agent-manager"; got != want {
		t.Fatalf("users[0].Name = %q, want %q", got, want)
	}
	if got, want := users[1].ID, "ou_dev"; got != want {
		t.Fatalf("users[1].ID = %q, want %q", got, want)
	}
	if got, want := users[1].Name, "u-dev"; got != want {
		t.Fatalf("users[1].Name = %q, want %q", got, want)
	}
}

func TestFeishuResolveBotUserUsesConfiguredOpenID(t *testing.T) {
	svc := NewServiceWithBotOpenIDResolver(
		map[string]AppConfig{
			"u-alice": {AppID: "cli_alice", AppSecret: "alice-secret"},
		},
		func(_ context.Context, app AppConfig) (BotInfo, error) {
			if got, want := app.AppID, "cli_alice"; got != want {
				t.Fatalf("resolve app_id = %q, want %q", got, want)
			}
			return BotInfo{OpenID: "ou_alice"}, nil
		},
	)

	user, ok, err := svc.ResolveBotUser(context.Background(), "u-alice")
	if err != nil {
		t.Fatalf("ResolveBotUser() error = %v", err)
	}
	if !ok {
		t.Fatal("ResolveBotUser() ok = false, want true")
	}
	if got, want := user.ID, "ou_alice"; got != want {
		t.Fatalf("user.ID = %q, want %q", got, want)
	}
	if got, want := user.Name, "u-alice"; got != want {
		t.Fatalf("user.Name = %q, want %q", got, want)
	}
}

func TestFeishuEnsureUserUsesConfiguredOpenID(t *testing.T) {
	svc := NewServiceWithBotOpenIDResolver(
		map[string]AppConfig{
			"u-alice": {AppID: "cli_alice", AppSecret: "alice-secret"},
		},
		func(_ context.Context, app AppConfig) (BotInfo, error) {
			if got, want := app.AppID, "cli_alice"; got != want {
				t.Fatalf("resolve app_id = %q, want %q", got, want)
			}
			return BotInfo{OpenID: "ou_alice"}, nil
		},
	)

	user, err := svc.EnsureUser(CreateUserRequest{
		ID:   "u-alice",
		Name: "alice",
		Role: "worker",
	})
	if err != nil {
		t.Fatalf("EnsureUser() error = %v", err)
	}
	if got, want := user.ID, "ou_alice"; got != want {
		t.Fatalf("user.ID = %q, want %q", got, want)
	}
	if got, want := user.Name, "u-alice"; got != want {
		t.Fatalf("user.Name = %q, want %q", got, want)
	}
}

func TestFeishuDeleteUserRemovesUser(t *testing.T) {
	svc := NewService()

	if _, err := svc.CreateUser(CreateUserRequest{ID: "ou_alice", Name: "Alice"}); err != nil {
		t.Fatalf("CreateUser() error = %v", err)
	}
	if err := svc.DeleteUser("ou_alice"); err != nil {
		t.Fatalf("DeleteUser() error = %v", err)
	}

	users := svc.ListUsers()
	for _, user := range users {
		if user.ID == "ou_alice" {
			t.Fatal("ListUsers() still contains deleted user")
		}
	}
}

func TestFeishuBotMembersInChatWithResolversIncludesConfiguredBots(t *testing.T) {
	apps := map[string]AppConfig{
		"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret"},
		"u-dev":         {AppID: "cli_dev", AppSecret: "dev-secret"},
		"u-qa":          {AppID: "cli_qa", AppSecret: "qa-secret"},
	}
	seenChecks := make([]string, 0)
	members, err := feishuBotMembersInChatWithResolvers(
		context.Background(),
		apps,
		"oc_alpha",
		map[string]struct{}{"ou_existing": {}},
		func(_ context.Context, app AppConfig) (BotInfo, error) {
			switch app.AppID {
			case "cli_manager":
				return BotInfo{OpenID: "ou_manager"}, nil
			case "cli_dev":
				return BotInfo{OpenID: "ou_existing"}, nil
			case "cli_qa":
				return BotInfo{OpenID: "ou_qa"}, nil
			default:
				return BotInfo{}, nil
			}
		},
		func(_ context.Context, app AppConfig, chatID string) (bool, error) {
			if got, want := chatID, "oc_alpha"; got != want {
				t.Fatalf("chat_id = %q, want %q", got, want)
			}
			seenChecks = append(seenChecks, app.AppID)
			return app.AppID != "cli_qa", nil
		},
	)
	if err != nil {
		t.Fatalf("feishuBotMembersInChatWithResolvers() error = %v", err)
	}
	if len(seenChecks) != 3 {
		t.Fatalf("checked apps = %+v, want all configured apps", seenChecks)
	}
	if len(members) != 1 {
		t.Fatalf("members len = %d, want 1", len(members))
	}
	if got, want := members[0].ID, "agent-manager"; got != want {
		t.Fatalf("member id = %q, want %q", got, want)
	}
	if got, want := members[0].Name, "agent-manager"; got != want {
		t.Fatalf("member name = %q, want %q", got, want)
	}
}

func TestFeishuCreateRoomUsesConfiguredAdminOpenID(t *testing.T) {
	var gotCreatorID string
	var gotCreateMemberAppIDs []string
	var gotAddReq AddChatMembersRequest
	svc := NewServiceWithCreateChatAndAddMembers(
		map[string]AppConfig{
			"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret", AdminOpenID: "ou_admin"},
			"u-dev":         {AppID: "cli_dev", AppSecret: "dev-secret"},
		},
		func(_ context.Context, _ AppConfig, req CreateChatRequest) (CreateChatResponse, error) {
			gotCreatorID = req.CreatorID
			gotCreateMemberAppIDs = append([]string(nil), req.MemberAppIDs...)
			return CreateChatResponse{ChatID: "oc_alpha", Name: req.Title, Description: req.Description}, nil
		},
		func(_ context.Context, _ AppConfig, req AddChatMembersRequest) error {
			gotAddReq = req
			return nil
		},
	)

	room, err := svc.CreateRoom(im.CreateRoomRequest{Title: "alpha", CreatorID: "admin", MemberIDs: []string{"agent-manager", "u-dev"}})
	if err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}

	if got, want := gotCreatorID, "ou_admin"; got != want {
		t.Fatalf("create chat creator_id = %q, want %q", got, want)
	}
	if len(gotCreateMemberAppIDs) != 0 {
		t.Fatalf("create chat member app_ids = %+v, want none", gotCreateMemberAppIDs)
	}
	if got, want := gotAddReq.ChatID, "oc_alpha"; got != want {
		t.Fatalf("add members chat_id = %q, want %q", got, want)
	}
	if len(gotAddReq.MemberBotIDs) != 1 || gotAddReq.MemberBotIDs[0] != "u-dev" {
		t.Fatalf("add member bot ids = %+v, want [u-dev]", gotAddReq.MemberBotIDs)
	}
	if len(gotAddReq.MemberAppIDs) != 1 || gotAddReq.MemberAppIDs[0] != "cli_dev" {
		t.Fatalf("add members app_ids = %+v, want [cli_dev]", gotAddReq.MemberAppIDs)
	}
	if got, want := strings.Join(room.Members, ","), "admin,agent-manager,u-dev"; got != want {
		t.Fatalf("room members = %+v, want manager recorded without invitation", room.Members)
	}
}

func TestFeishuCreateRoomResolvesManagerAppByAgentID(t *testing.T) {
	var gotApp AppConfig
	var gotAddReq AddChatMembersRequest
	svc := NewServiceWithProvider(testFeishuConfigProvider{
		bots: map[string]AppConfig{
			"pt-manager": {AppID: "cli_manager", AppSecret: "manager-secret"},
			"pt-worker":  {AppID: "cli_worker", AppSecret: "worker-secret"},
		},
		agentBots: map[string]string{
			feishuManagerAgentID: "pt-manager",
		},
		adminOpenID: "ou_admin",
	})
	svc.createChat = func(_ context.Context, app AppConfig, req CreateChatRequest) (CreateChatResponse, error) {
		gotApp = app
		if got, want := req.CreatorID, "ou_admin"; got != want {
			t.Fatalf("create chat creator_id = %q, want %q", got, want)
		}
		return CreateChatResponse{ChatID: "oc_agent_manager", Name: req.Title}, nil
	}
	svc.addChatMembers = func(_ context.Context, _ AppConfig, req AddChatMembersRequest) error {
		gotAddReq = req
		return nil
	}

	if _, err := svc.CreateRoom(im.CreateRoomRequest{
		Title:     "alpha",
		CreatorID: "user-manager",
		MemberIDs: []string{"pt-manager", "pt-worker"},
	}); err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}
	if got, want := gotApp.AppID, "cli_manager"; got != want {
		t.Fatalf("create chat app_id = %q, want %q", got, want)
	}
	if got, want := strings.Join(gotAddReq.MemberBotIDs, ","), "pt-worker"; got != want {
		t.Fatalf("add member bot ids = %+v, want %q", gotAddReq.MemberBotIDs, want)
	}
	if got, want := strings.Join(gotAddReq.MemberAppIDs, ","), "cli_worker"; got != want {
		t.Fatalf("add member app ids = %+v, want %q", gotAddReq.MemberAppIDs, want)
	}
}

func TestFeishuCreateRoomRejectsLegacyManagerAppKey(t *testing.T) {
	svc := NewService(map[string]AppConfig{
		"manager": {AppID: "cli_manager", AppSecret: "manager-secret", AdminOpenID: "ou_admin"},
	})

	_, err := svc.CreateRoom(im.CreateRoomRequest{Title: "alpha", CreatorID: "user-manager"})
	if err == nil || !strings.Contains(err.Error(), `feishu app is not configured for "agent-manager"`) {
		t.Fatalf("CreateRoom() error = %v, want canonical Manager config error", err)
	}
}

func TestFeishuCreateRoomRequiresConfiguredMemberBots(t *testing.T) {
	svc := NewServiceWithCreateChatAndAddMembers(
		map[string]AppConfig{"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret", AdminOpenID: "ou_admin"}},
		func(context.Context, AppConfig, CreateChatRequest) (CreateChatResponse, error) {
			t.Fatal("createChat should not be called for an unconfigured member bot")
			return CreateChatResponse{}, nil
		},
		func(context.Context, AppConfig, AddChatMembersRequest) error { return nil },
	)

	_, err := svc.CreateRoom(im.CreateRoomRequest{
		Title:     "alpha",
		CreatorID: "u-manager",
		MemberIDs: []string{"u-dev"},
	})
	if err == nil || !strings.Contains(err.Error(), `feishu app is not configured for bot "u-dev"`) {
		t.Fatalf("CreateRoom() error = %v, want configured bot error", err)
	}
}

func TestFeishuCreateRoomReportsCreatedChatIDWhenAddMembersFails(t *testing.T) {
	svc := NewServiceWithCreateChatAndAddMembers(
		map[string]AppConfig{
			"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret", AdminOpenID: "ou_admin"},
			"u-dev":         {AppID: "cli_dev", AppSecret: "dev-secret"},
		},
		func(_ context.Context, _ AppConfig, req CreateChatRequest) (CreateChatResponse, error) {
			if len(req.MemberAppIDs) != 0 {
				t.Fatalf("create chat member app_ids = %+v, want none", req.MemberAppIDs)
			}
			return CreateChatResponse{ChatID: "oc_alpha", Name: req.Title, Description: req.Description}, nil
		},
		func(context.Context, AppConfig, AddChatMembersRequest) error {
			return fmt.Errorf("feishu add failed")
		},
	)

	_, err := svc.CreateRoom(im.CreateRoomRequest{
		Title:     "alpha",
		CreatorID: "u-manager",
		MemberIDs: []string{"u-dev"},
	})
	if err == nil ||
		!strings.Contains(err.Error(), "create feishu chat oc_alpha succeeded but add members failed") ||
		!strings.Contains(err.Error(), "feishu add failed") {
		t.Fatalf("CreateRoom() error = %v, want created chat id and add failure", err)
	}
}

func TestFeishuDeleteRoomUsesConfiguredApp(t *testing.T) {
	var gotApp AppConfig
	var gotRoomID string
	svc := NewServiceWithDeleteChat(
		map[string]AppConfig{"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret", AdminOpenID: "ou_admin"}},
		func(_ context.Context, app AppConfig, roomID string) error {
			gotApp = app
			gotRoomID = roomID
			return nil
		},
	)

	if err := svc.DeleteRoom("oc_alpha"); err != nil {
		t.Fatalf("DeleteRoom() error = %v", err)
	}
	if got, want := gotApp.AppID, "cli_manager"; got != want {
		t.Fatalf("delete app_id = %q, want %q", got, want)
	}
	if got, want := gotRoomID, "oc_alpha"; got != want {
		t.Fatalf("delete room_id = %q, want %q", got, want)
	}
}

func TestFeishuSendMessageUsesSenderAppAndStoresLocalMessage(t *testing.T) {
	var gotApp AppConfig
	var gotReq SendMessageRequest
	svc := NewServiceWithSendMessage(
		map[string]AppConfig{"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret"}},
		func(_ context.Context, app AppConfig, req SendMessageRequest) (SendMessageResponse, error) {
			gotApp = app
			gotReq = req
			return SendMessageResponse{MessageID: "om_1", SenderOpenID: "ou_manager"}, nil
		},
	)
	svc.rooms["oc_alpha"] = &im.Room{ID: "oc_alpha", Title: "alpha", Members: []string{"u-manager"}}

	message, err := svc.SendMessage(im.CreateMessageRequest{
		RoomID:   "oc_alpha",
		SenderID: "u-manager",
		Content:  "hello",
	})
	if err != nil {
		t.Fatalf("SendMessage() error = %v", err)
	}

	if gotApp.AppID != "cli_manager" {
		t.Fatalf("send app = %+v, want manager app", gotApp)
	}
	if gotReq.ChatID != "oc_alpha" || gotReq.Content != "hello" || gotReq.UUID == "" {
		t.Fatalf("send request = %+v, want chat/content/uuid", gotReq)
	}
	if message.ID != "om_1" || message.SenderID != "ou_manager" || message.Content != "hello" {
		t.Fatalf("message = %+v, want sent message", message)
	}
	if len(svc.rooms["oc_alpha"].Messages) != 1 || svc.rooms["oc_alpha"].Messages[0].ID != "om_1" {
		t.Fatalf("stored messages = %+v, want om_1", svc.rooms["oc_alpha"].Messages)
	}
}

func TestFeishuRuntimeErrorUsesMarkdownCard(t *testing.T) {
	var gotReq SendMessageRequest
	svc := NewServiceWithSendMessage(
		map[string]AppConfig{"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret"}},
		func(_ context.Context, _ AppConfig, req SendMessageRequest) (SendMessageResponse, error) {
			gotReq = req
			return SendMessageResponse{MessageID: "om_error", SenderOpenID: "ou_manager"}, nil
		},
	)
	svc.rooms["oc_alpha"] = &im.Room{ID: "oc_alpha", Members: []string{"u-manager"}}

	_, err := svc.SendMessage(im.CreateMessageRequest{
		RoomID:   "oc_alpha",
		SenderID: "u-manager",
		Content:  "模型服务暂时不可用，请稍后重试。",
		Metadata: map[string]any{"csgclaw": map[string]any{"runtime_error": true}},
	})
	if err != nil {
		t.Fatalf("SendMessage() error = %v", err)
	}
	if !gotReq.Markdown {
		t.Fatal("runtime error was not sent as a Markdown card")
	}
}

func TestFeishuUpdateMessageUsesSenderAppAndUpdatesLocalMessage(t *testing.T) {
	var gotApp AppConfig
	var gotReq UpdateMessageRequest
	svc := NewServiceWithUpdateMessage(
		map[string]AppConfig{"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret"}},
		func(_ context.Context, app AppConfig, req UpdateMessageRequest) (UpdateMessageResponse, error) {
			gotApp = app
			gotReq = req
			return UpdateMessageResponse{MessageID: req.MessageID}, nil
		},
	)
	svc.rooms["oc_alpha"] = &im.Room{
		ID:      "oc_alpha",
		Title:   "alpha",
		Members: []string{"manager"},
		Messages: []im.Message{
			{ID: "om_root", SenderID: "ou_manager", Kind: im.MessageKindMessage, Content: "\u200b"},
		},
	}

	message, err := svc.UpdateMessage(UpdateMessageRequest{
		RoomID:    "oc_alpha",
		SenderID:  "manager",
		MessageID: "om_root",
		Content:   "final answer",
	})
	if err != nil {
		t.Fatalf("UpdateMessage() error = %v", err)
	}

	if gotApp.AppID != "cli_manager" {
		t.Fatalf("update app = %+v, want manager app", gotApp)
	}
	if gotReq.RoomID != "oc_alpha" || gotReq.SenderID != "manager" || gotReq.MessageID != "om_root" || gotReq.Content != "final answer" {
		t.Fatalf("update request = %+v, want room/sender/message/content", gotReq)
	}
	if message.ID != "om_root" || message.SenderID != "ou_manager" || message.Content != "final answer" {
		t.Fatalf("message = %+v, want updated local root", message)
	}
	if got := svc.rooms["oc_alpha"].Messages[0].Content; got != "final answer" {
		t.Fatalf("stored root content = %q, want final answer", got)
	}
}

func TestFeishuUpdateMessageRequiresRoomID(t *testing.T) {
	svc := NewServiceWithUpdateMessage(
		map[string]AppConfig{"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret"}},
		func(context.Context, AppConfig, UpdateMessageRequest) (UpdateMessageResponse, error) {
			t.Fatal("updateMessage should not be called without room_id")
			return UpdateMessageResponse{}, nil
		},
	)

	_, err := svc.UpdateMessage(UpdateMessageRequest{
		SenderID:  "manager",
		MessageID: "om_root",
		Content:   "final answer",
	})
	if err == nil || !strings.Contains(err.Error(), "room_id is required") {
		t.Fatalf("UpdateMessage() error = %v, want room_id validation", err)
	}
}

func TestFeishuMessageReactionUsesSenderApp(t *testing.T) {
	var gotCreateApp AppConfig
	var gotCreateReq CreateMessageReactionRequest
	var gotDeleteApp AppConfig
	var gotDeleteReq DeleteMessageReactionRequest
	svc := NewServiceWithMessageReaction(
		map[string]AppConfig{"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret"}},
		func(_ context.Context, app AppConfig, req CreateMessageReactionRequest) (CreateMessageReactionResponse, error) {
			gotCreateApp = app
			gotCreateReq = req
			return CreateMessageReactionResponse{ReactionID: "reaction-1"}, nil
		},
		func(_ context.Context, app AppConfig, req DeleteMessageReactionRequest) error {
			gotDeleteApp = app
			gotDeleteReq = req
			return nil
		},
	)

	created, err := svc.CreateMessageReaction(CreateMessageReactionRequest{
		SenderID:  "manager",
		MessageID: "om_user",
		EmojiType: "Pin",
	})
	if err != nil {
		t.Fatalf("CreateMessageReaction() error = %v", err)
	}
	if created.ReactionID != "reaction-1" {
		t.Fatalf("ReactionID = %q, want reaction-1", created.ReactionID)
	}
	if gotCreateApp.AppID != "cli_manager" {
		t.Fatalf("create app = %+v, want manager app", gotCreateApp)
	}
	if gotCreateReq.SenderID != "manager" || gotCreateReq.MessageID != "om_user" || gotCreateReq.EmojiType != "Pin" {
		t.Fatalf("create request = %+v, want sender/message/emoji", gotCreateReq)
	}

	if err := svc.DeleteMessageReaction(DeleteMessageReactionRequest{
		SenderID:   "manager",
		MessageID:  "om_user",
		ReactionID: created.ReactionID,
	}); err != nil {
		t.Fatalf("DeleteMessageReaction() error = %v", err)
	}
	if gotDeleteApp.AppID != "cli_manager" {
		t.Fatalf("delete app = %+v, want manager app", gotDeleteApp)
	}
	if gotDeleteReq.SenderID != "manager" || gotDeleteReq.MessageID != "om_user" || gotDeleteReq.ReactionID != "reaction-1" {
		t.Fatalf("delete request = %+v, want sender/message/reaction", gotDeleteReq)
	}
}

func TestFeishuSendMessagePassesThreadRootIDForReply(t *testing.T) {
	var gotReq SendMessageRequest
	svc := NewServiceWithSendMessage(
		map[string]AppConfig{"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret"}},
		func(_ context.Context, _ AppConfig, req SendMessageRequest) (SendMessageResponse, error) {
			gotReq = req
			return SendMessageResponse{MessageID: "om_reply", SenderOpenID: "ou_manager"}, nil
		},
	)
	svc.rooms["oc_alpha"] = &im.Room{ID: "oc_alpha", Title: "alpha", Members: []string{"u-manager"}}

	message, err := svc.SendMessage(im.CreateMessageRequest{
		RoomID:   "oc_alpha",
		SenderID: "u-manager",
		Content:  "thread reply",
		RelatesTo: &im.MessageRelation{
			RelType: im.RelationTypeThread,
			EventID: "om_root",
		},
	})
	if err != nil {
		t.Fatalf("SendMessage() error = %v", err)
	}

	if gotReq.ThreadRootID != "om_root" {
		t.Fatalf("send request = %+v, want thread reply request", gotReq)
	}
	if message.RelatesTo == nil || message.RelatesTo.RelType != im.RelationTypeThread || message.RelatesTo.EventID != "om_root" {
		t.Fatalf("message.RelatesTo = %+v, want thread relation", message.RelatesTo)
	}
}

func TestFeishuSendMessageKeepsSlashShorthandAsPlainMessage(t *testing.T) {
	var gotReq SendMessageRequest
	svc := NewServiceWithSendMessage(
		map[string]AppConfig{"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret"}},
		func(_ context.Context, _ AppConfig, req SendMessageRequest) (SendMessageResponse, error) {
			gotReq = req
			return SendMessageResponse{MessageID: "om_skill", SenderOpenID: "ou_manager"}, nil
		},
	)
	svc.rooms["oc_alpha"] = &im.Room{ID: "oc_alpha", Title: "alpha", Members: []string{"u-manager"}}

	message, err := svc.SendMessage(im.CreateMessageRequest{
		RoomID:   "oc_alpha",
		SenderID: "u-manager",
		Content:  "/skill-creator create a review skill",
	})
	if err != nil {
		t.Fatalf("SendMessage() error = %v", err)
	}

	want := "/skill-creator create a review skill"
	if gotReq.Content != want {
		t.Fatalf("send content = %q, want plain slash text %q", gotReq.Content, want)
	}
	if message.Content != want {
		t.Fatalf("message content = %q, want plain slash text %q", message.Content, want)
	}
	if svc.rooms["oc_alpha"].Messages[0].Content != want {
		t.Fatalf("stored content = %q, want plain slash text %q", svc.rooms["oc_alpha"].Messages[0].Content, want)
	}
}

func TestFeishuSendMessageResolvesMentionApp(t *testing.T) {
	var gotReq SendMessageRequest
	svc := NewServiceWithSendMessage(
		map[string]AppConfig{
			"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret"},
			"u-dev":         {AppID: "cli_dev", AppSecret: "dev-secret"},
		},
		func(_ context.Context, _ AppConfig, req SendMessageRequest) (SendMessageResponse, error) {
			gotReq = req
			return SendMessageResponse{MessageID: "om_mention", SenderOpenID: "ou_manager", MentionOpenID: "ou_dev"}, nil
		},
	)
	svc.rooms["oc_alpha"] = &im.Room{ID: "oc_alpha", Title: "alpha", Members: []string{"u-manager", "u-dev"}}

	message, err := svc.SendMessage(im.CreateMessageRequest{
		RoomID:    "oc_alpha",
		SenderID:  "u-manager",
		Content:   "hello",
		MentionID: "u-dev",
	})
	if err != nil {
		t.Fatalf("SendMessage() error = %v", err)
	}

	if gotReq.MentionID != "u-dev" || gotReq.MentionAppConfig.AppID != "cli_dev" || gotReq.MentionAppConfig.AppSecret != "dev-secret" {
		t.Fatalf("send request = %+v, want mention app config", gotReq)
	}
	if message.SenderID != "ou_manager" {
		t.Fatalf("message sender_id = %q, want ou_manager", message.SenderID)
	}
	if len(message.Mentions) != 1 || message.Mentions[0].ID != "ou_dev" || message.Mentions[0].Name != "u-dev" {
		t.Fatalf("message mentions = %+v, want ou_dev", message.Mentions)
	}
}

func TestFeishuSendMessageResolvesHumanMentionOpenID(t *testing.T) {
	var gotReq SendMessageRequest
	svc := NewServiceWithProvider(testFeishuConfigProvider{
		bots: map[string]AppConfig{
			"pt-manager": {AppID: "cli_manager", AppSecret: "manager-secret"},
		},
		agentBots: map[string]string{
			feishuManagerAgentID: "pt-manager",
		},
		mentionOpenIDs: map[string]string{
			"admin": "ou_admin",
		},
	})
	svc.sendMessage = func(_ context.Context, _ AppConfig, req SendMessageRequest) (SendMessageResponse, error) {
		gotReq = req
		return SendMessageResponse{MessageID: "om_admin", SenderOpenID: "ou_manager"}, nil
	}
	svc.rooms["oc_alpha"] = &im.Room{ID: "oc_alpha", Title: "alpha", Members: []string{"manager", "admin"}}

	message, err := svc.SendMessage(im.CreateMessageRequest{
		RoomID:    "oc_alpha",
		SenderID:  "manager",
		Content:   "hello admin",
		MentionID: "admin",
	})
	if err != nil {
		t.Fatalf("SendMessage() error = %v", err)
	}

	if gotReq.MentionID != "admin" || gotReq.MentionOpenID != "ou_admin" {
		t.Fatalf("send request = %+v, want human mention open_id", gotReq)
	}
	if gotReq.MentionAppConfig != (AppConfig{}) {
		t.Fatalf("send request mention app = %+v, want zero app config for human mention", gotReq.MentionAppConfig)
	}
	if len(message.Mentions) != 1 || message.Mentions[0].ID != "ou_admin" || message.Mentions[0].Name != "admin" {
		t.Fatalf("message mentions = %+v, want ou_admin", message.Mentions)
	}
}

func TestFeishuSendMessageWithMentionPublishesMessageEvent(t *testing.T) {
	svc := NewServiceWithSendMessage(
		map[string]AppConfig{
			"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret"},
			"u-dev":         {AppID: "cli_dev", AppSecret: "dev-secret"},
		},
		func(_ context.Context, _ AppConfig, _ SendMessageRequest) (SendMessageResponse, error) {
			return SendMessageResponse{MessageID: "om_mention", SenderOpenID: "ou_manager", MentionOpenID: "ou_dev"}, nil
		},
	)
	svc.rooms["oc_alpha"] = &im.Room{ID: "oc_alpha", Title: "alpha", Members: []string{"u-manager", "u-dev"}}
	events, cancel := svc.MessageBus().Subscribe()
	defer cancel()

	message, err := svc.SendMessage(im.CreateMessageRequest{
		RoomID:    "oc_alpha",
		SenderID:  "u-manager",
		Content:   "hello",
		MentionID: "u-dev",
	})
	if err != nil {
		t.Fatalf("SendMessage() error = %v", err)
	}

	select {
	case evt := <-events:
		if evt.Type != MessageEventTypeMessageCreated {
			t.Fatalf("event type = %q, want %q", evt.Type, MessageEventTypeMessageCreated)
		}
		if evt.RoomID != "oc_alpha" {
			t.Fatalf("event room_id = %q, want oc_alpha", evt.RoomID)
		}
		if evt.MentionBotID != "u-dev" {
			t.Fatalf("event mention_bot_id = %q, want u-dev", evt.MentionBotID)
		}
		if evt.Message == nil || evt.Message.ID != message.ID {
			t.Fatalf("event message = %+v, want message %q", evt.Message, message.ID)
		}
		if evt.Message.SenderID != "ou_manager" {
			t.Fatalf("event sender_id = %q, want ou_manager", evt.Message.SenderID)
		}
		if len(evt.Message.Mentions) != 1 || evt.Message.Mentions[0].ID != "ou_dev" || evt.Message.Mentions[0].Name != "u-dev" {
			t.Fatalf("event mentions = %+v, want ou_dev", evt.Message.Mentions)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for feishu message event")
	}
}

func TestFeishuSendMessageWithoutMentionDoesNotPublishMessageEvent(t *testing.T) {
	svc := NewServiceWithSendMessage(
		map[string]AppConfig{"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret"}},
		func(_ context.Context, _ AppConfig, _ SendMessageRequest) (SendMessageResponse, error) {
			return SendMessageResponse{MessageID: "om_plain", SenderOpenID: "ou_manager"}, nil
		},
	)
	svc.rooms["oc_alpha"] = &im.Room{ID: "oc_alpha", Title: "alpha", Members: []string{"u-manager"}}
	events, cancel := svc.MessageBus().Subscribe()
	defer cancel()

	if _, err := svc.SendMessage(im.CreateMessageRequest{
		RoomID:   "oc_alpha",
		SenderID: "u-manager",
		Content:  "hello",
	}); err != nil {
		t.Fatalf("SendMessage() error = %v", err)
	}

	select {
	case evt := <-events:
		t.Fatalf("unexpected event = %+v", evt)
	case <-time.After(20 * time.Millisecond):
	}
}

func TestFeishuSendMessageRequiresMentionApp(t *testing.T) {
	svc := NewServiceWithSendMessage(
		map[string]AppConfig{"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret"}},
		func(context.Context, AppConfig, SendMessageRequest) (SendMessageResponse, error) {
			t.Fatal("sendMessage should not be called without mention app config")
			return SendMessageResponse{}, nil
		},
	)

	_, err := svc.SendMessage(im.CreateMessageRequest{
		RoomID:    "oc_alpha",
		SenderID:  "u-manager",
		Content:   "hello",
		MentionID: "u-dev",
	})
	if err == nil || !strings.Contains(err.Error(), `feishu app is not configured for mention "u-dev"`) {
		t.Fatalf("SendMessage() error = %v, want mention app config error", err)
	}
}

func TestFeishuCreateRoomUsesManagerAppRegardlessOfCreatorID(t *testing.T) {
	svc := NewServiceWithCreateChatAndAddMembers(
		map[string]AppConfig{"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret", AdminOpenID: "ou_admin"}},
		func(_ context.Context, app AppConfig, _ CreateChatRequest) (CreateChatResponse, error) {
			if got, want := app.AppID, "cli_manager"; got != want {
				t.Fatalf("create chat app_id = %q, want %q", got, want)
			}
			return CreateChatResponse{ChatID: "oc_alpha"}, nil
		},
		func(context.Context, AppConfig, AddChatMembersRequest) error { return nil },
	)

	room, err := svc.CreateRoom(im.CreateRoomRequest{Title: "alpha", CreatorID: "u-missing"})
	if err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}
	if got, want := room.ID, "oc_alpha"; got != want {
		t.Fatalf("room id = %q, want %q", got, want)
	}
}

func TestFeishuListRoomsCallsConfiguredApp(t *testing.T) {
	var gotApp AppConfig
	svc := NewServiceWithCreateChatAndAddMembers(
		map[string]AppConfig{
			"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret", AdminOpenID: "ou_admin"},
			"u-dev":         {AppID: "cli_dev", AppSecret: "dev-secret"},
		},
		func(_ context.Context, _ AppConfig, req CreateChatRequest) (CreateChatResponse, error) {
			return CreateChatResponse{ChatID: "oc_alpha", Name: req.Title, Description: req.Description}, nil
		},
		func(context.Context, AppConfig, AddChatMembersRequest) error { return nil },
	)
	svc.resolveBotInfo = testBotInfoResolver(t, map[string]string{
		"cli_manager": "ou_manager",
		"cli_dev":     "ou_dev",
	})
	svc.listChats = func(_ context.Context, app AppConfig) ([]im.Room, error) {
		gotApp = app
		return []im.Room{
			{ID: "oc_beta", Title: "beta", Members: []string{"ou_manager", "ou_external"}},
			{ID: "oc_alpha", Title: "alpha", Members: []string{"ou_manager", "ou_external"}},
		}, nil
	}

	if _, err := svc.CreateRoom(im.CreateRoomRequest{
		Title:     "alpha",
		CreatorID: "u-manager",
		MemberIDs: []string{"u-dev"},
	}); err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}

	rooms, err := svc.ListRooms()
	if err != nil {
		t.Fatalf("ListRooms() error = %v", err)
	}

	if got, want := gotApp.AppID, "cli_manager"; got != want {
		t.Fatalf("list rooms app_id = %q, want %q", got, want)
	}
	if len(rooms) != 2 {
		t.Fatalf("rooms len = %d, want 2", len(rooms))
	}
	if got, want := rooms[0].ID, "oc_alpha"; got != want {
		t.Fatalf("first room id = %q, want %q", got, want)
	}
	if got, want := strings.Join(rooms[0].Members, ","), "agent-manager,ou_external"; got != want {
		t.Fatalf("first room members = %+v, want realtime mapped members", rooms[0].Members)
	}
	if got, want := strings.Join(rooms[1].Members, ","), "agent-manager,ou_external"; got != want {
		t.Fatalf("uncached room members = %+v, want mapped bot ids and unmapped ids preserved", rooms[1].Members)
	}
}

func TestFeishuListRoomMessagesFetchesAllMessagesAndUpdatesCache(t *testing.T) {
	var gotApp AppConfig
	var gotRoomID string
	fetchedAt := time.Unix(5, 0).UTC()
	svc := NewServiceWithListRoomMessages(
		map[string]AppConfig{
			"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret"},
			"u-dev":         {AppID: "cli_dev", AppSecret: "dev-secret"},
		},
		func(_ context.Context, app AppConfig, roomID string) ([]im.Message, error) {
			gotApp = app
			gotRoomID = roomID
			return []im.Message{
				{ID: "om_1", SenderID: "ou_manager", Kind: im.MessageKindMessage, Content: "hello", CreatedAt: fetchedAt, Mentions: []im.Mention{{ID: "ou_dev", Name: "dev"}, {ID: "ou_external", Name: "External"}}},
				{ID: "om_2", SenderID: "ou_dev", Kind: im.MessageKindMessage, Content: "world", CreatedAt: fetchedAt.Add(time.Second)},
				{ID: "om_3", SenderID: "ou_external", Kind: im.MessageKindMessage, Content: "external", CreatedAt: fetchedAt.Add(2 * time.Second)},
			}, nil
		},
	)
	svc.resolveBotInfo = testBotInfoResolver(t, map[string]string{
		"cli_manager": "ou_manager",
		"cli_dev":     "ou_dev",
	})
	svc.rooms["oc_alpha"] = &im.Room{
		ID:       "oc_alpha",
		Title:    "alpha",
		Messages: []im.Message{{ID: "om_old", Content: "old"}},
	}

	messages, err := svc.ListRoomMessages("oc_alpha")
	if err != nil {
		t.Fatalf("ListRoomMessages() error = %v", err)
	}

	if gotApp.AppID != "cli_manager" {
		t.Fatalf("list messages app = %+v, want manager app", gotApp)
	}
	if gotRoomID != "oc_alpha" {
		t.Fatalf("list messages room_id = %q, want oc_alpha", gotRoomID)
	}
	if len(messages) != 3 || messages[0].ID != "om_1" || messages[1].ID != "om_2" || messages[2].ID != "om_3" {
		t.Fatalf("messages = %+v, want fetched messages", messages)
	}
	if messages[0].SenderID != "agent-manager" || messages[1].SenderID != "u-dev" || messages[2].SenderID != "ou_external" {
		t.Fatalf("message senders = %+v, want bot ids with unmapped sender preserved", messages)
	}
	if len(messages[0].Mentions) != 2 || messages[0].Mentions[0].ID != "u-dev" || messages[0].Mentions[1].ID != "ou_external" {
		t.Fatalf("message mentions = %+v, want mapped bot ids and unmapped mentions preserved", messages[0].Mentions)
	}
	if len(svc.rooms["oc_alpha"].Messages) != 3 || svc.rooms["oc_alpha"].Messages[0].ID != "om_1" || svc.rooms["oc_alpha"].Messages[0].SenderID != "agent-manager" {
		t.Fatalf("cached messages = %+v, want fetched messages", svc.rooms["oc_alpha"].Messages)
	}
	messages[0].ID = "mutated"
	if got, want := svc.rooms["oc_alpha"].Messages[0].ID, "om_1"; got != want {
		t.Fatalf("cached message id after caller mutation = %q, want %q", got, want)
	}
}

func TestFeishuListRoomMessagesRequestsAPIWithoutLocalRoomValidation(t *testing.T) {
	var gotRoomIDs []string
	svc := NewServiceWithListRoomMessages(
		map[string]AppConfig{"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret"}},
		func(_ context.Context, _ AppConfig, roomID string) ([]im.Message, error) {
			gotRoomIDs = append(gotRoomIDs, roomID)
			return []im.Message{{ID: "om_1"}}, nil
		},
	)
	svc.resolveBotInfo = testBotInfoResolver(t, map[string]string{"cli_manager": "ou_manager"})

	if _, err := svc.ListRoomMessages(" "); err != nil {
		t.Fatalf("ListRoomMessages() with blank room_id error = %v", err)
	}
	if _, err := svc.ListRoomMessages("missing"); err != nil {
		t.Fatalf("ListRoomMessages() with missing local room error = %v", err)
	}

	if len(gotRoomIDs) != 2 || gotRoomIDs[0] != " " || gotRoomIDs[1] != "missing" {
		t.Fatalf("list messages room_ids = %+v, want blank and missing room ids passed through", gotRoomIDs)
	}
}

func TestFeishuAddRoomMembersCallsConfiguredApp(t *testing.T) {
	var gotApp AppConfig
	var gotReq AddChatMembersRequest
	svc := NewServiceWithCreateChatAndAddMembers(
		map[string]AppConfig{
			"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret", AdminOpenID: "ou_admin"},
			"u-alice":       {AppID: "cli_alice", AppSecret: "alice-secret"},
		},
		func(_ context.Context, _ AppConfig, req CreateChatRequest) (CreateChatResponse, error) {
			return CreateChatResponse{ChatID: "oc_alpha", Name: req.Title, Description: req.Description}, nil
		},
		func(_ context.Context, app AppConfig, req AddChatMembersRequest) error {
			gotApp = app
			gotReq = req
			return nil
		},
	)

	if _, err := svc.CreateUser(CreateUserRequest{ID: "u-manager", Name: "Manager"}); err != nil {
		t.Fatalf("CreateUser(manager) error = %v", err)
	}
	if _, err := svc.CreateUser(CreateUserRequest{ID: "u-alice", Name: "Alice"}); err != nil {
		t.Fatalf("CreateUser(alice) error = %v", err)
	}
	if _, err := svc.CreateRoom(im.CreateRoomRequest{Title: "alpha", CreatorID: "u-manager"}); err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}

	room, err := svc.AddRoomMembers(im.AddRoomMembersRequest{
		RoomID:  "oc_alpha",
		UserIDs: []string{"u-alice"},
	})
	if err != nil {
		t.Fatalf("AddRoomMembers() error = %v", err)
	}

	if got, want := gotApp.AppID, "cli_manager"; got != want {
		t.Fatalf("add members app_id = %q, want %q", got, want)
	}
	if got, want := gotReq.ChatID, "oc_alpha"; got != want {
		t.Fatalf("add members chat_id = %q, want %q", got, want)
	}
	if len(gotReq.MemberBotIDs) != 1 || gotReq.MemberBotIDs[0] != "u-alice" {
		t.Fatalf("add member bot ids = %+v, want [u-alice]", gotReq.MemberBotIDs)
	}
	if len(gotReq.MemberAppIDs) != 1 || gotReq.MemberAppIDs[0] != "cli_alice" {
		t.Fatalf("add members app_ids = %+v, want [cli_alice]", gotReq.MemberAppIDs)
	}
	if len(room.Members) != 2 {
		t.Fatalf("members = %+v, want two users", room.Members)
	}
}

func TestFeishuAddRoomMembersRequiresConfiguredBot(t *testing.T) {
	svc := NewServiceWithCreateChatAndAddMembers(
		map[string]AppConfig{"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret", AdminOpenID: "ou_admin"}},
		func(_ context.Context, _ AppConfig, req CreateChatRequest) (CreateChatResponse, error) {
			return CreateChatResponse{ChatID: "oc_alpha", Name: req.Title, Description: req.Description}, nil
		},
		func(_ context.Context, _ AppConfig, req AddChatMembersRequest) error {
			t.Fatalf("addChatMembers should not be called for an unconfigured bot: %+v", req)
			return nil
		},
	)

	if _, err := svc.CreateUser(CreateUserRequest{ID: "u-manager", Name: "Manager"}); err != nil {
		t.Fatalf("CreateUser(manager) error = %v", err)
	}
	if _, err := svc.CreateRoom(im.CreateRoomRequest{Title: "alpha", CreatorID: "u-manager"}); err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}

	_, err := svc.AddRoomMembers(im.AddRoomMembersRequest{
		RoomID:  "oc_alpha",
		UserIDs: []string{"u-alice"},
	})
	if err == nil || !strings.Contains(err.Error(), `feishu app is not configured for bot "u-alice"`) {
		t.Fatalf("AddRoomMembers() error = %v, want configured bot error", err)
	}
}

func TestFeishuAddRoomMembersLetsFeishuValidateRoomID(t *testing.T) {
	var gotReq AddChatMembersRequest
	svc := NewServiceWithCreateChatAndAddMembers(
		map[string]AppConfig{
			"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret", AdminOpenID: "ou_admin"},
			"u-alice":       {AppID: "cli_alice", AppSecret: "alice-secret"},
		},
		func(context.Context, AppConfig, CreateChatRequest) (CreateChatResponse, error) {
			t.Fatal("createChat should not be called")
			return CreateChatResponse{}, nil
		},
		func(_ context.Context, _ AppConfig, req AddChatMembersRequest) error {
			gotReq = req
			return nil
		},
	)

	room, err := svc.AddRoomMembers(im.AddRoomMembersRequest{
		RoomID:    "oc_external",
		InviterID: "u-manager",
		UserIDs:   []string{"u-alice"},
	})
	if err != nil {
		t.Fatalf("AddRoomMembers() error = %v", err)
	}
	if got, want := gotReq.ChatID, "oc_external"; got != want {
		t.Fatalf("add members chat_id = %q, want %q", got, want)
	}
	if got, want := room.ID, "oc_external"; got != want {
		t.Fatalf("room id = %q, want %q", got, want)
	}
	if len(room.Members) != 1 || room.Members[0] != "u-alice" {
		t.Fatalf("members = %+v, want [u-alice]", room.Members)
	}
}

func TestFeishuListRoomMembersCallsConfiguredApp(t *testing.T) {
	var gotApp AppConfig
	var gotRoomID string
	svc := NewServiceWithCreateChatAndAddMembers(
		map[string]AppConfig{
			"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret", AdminOpenID: "ou_admin"},
			"u-alice":       {AppID: "cli_alice", AppSecret: "alice-secret"},
		},
		func(_ context.Context, _ AppConfig, req CreateChatRequest) (CreateChatResponse, error) {
			return CreateChatResponse{ChatID: "oc_alpha", Name: req.Title, Description: req.Description}, nil
		},
		func(context.Context, AppConfig, AddChatMembersRequest) error { return nil },
	)
	svc.resolveBotInfo = testBotInfoResolver(t, map[string]string{
		"cli_manager": "ou_manager",
		"cli_alice":   "ou_alice",
	})
	svc.listChatMembers = func(_ context.Context, app AppConfig, apps map[string]AppConfig, roomID string) ([]im.User, error) {
		gotApp = app
		gotRoomID = roomID
		if got, want := apps["agent-manager"].AppID, "cli_manager"; got != want {
			t.Fatalf("list members apps manager app_id = %q, want %q", got, want)
		}
		return []im.User{{ID: "ou_alice", Name: "Alice"}, {ID: "ou_external", Name: "External"}}, nil
	}

	if _, err := svc.CreateUser(CreateUserRequest{ID: "u-manager", Name: "Manager"}); err != nil {
		t.Fatalf("CreateUser(manager) error = %v", err)
	}
	if _, err := svc.CreateUser(CreateUserRequest{ID: "u-alice", Name: "Alice Local", Role: "worker", Avatar: "AL"}); err != nil {
		t.Fatalf("CreateUser(alice) error = %v", err)
	}
	if _, err := svc.CreateRoom(im.CreateRoomRequest{Title: "alpha", CreatorID: "u-manager"}); err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}

	members, err := svc.ListRoomMembers("oc_alpha")
	if err != nil {
		t.Fatalf("ListRoomMembers() error = %v", err)
	}
	if got, want := gotApp.AppID, "cli_manager"; got != want {
		t.Fatalf("list members app_id = %q, want %q", got, want)
	}
	if got, want := gotRoomID, "oc_alpha"; got != want {
		t.Fatalf("list members room_id = %q, want %q", got, want)
	}
	if len(members) != 2 {
		t.Fatalf("members len = %d, want 2", len(members))
	}
	if got, want := members[0].ID, "u-alice"; got != want {
		t.Fatalf("first member id = %q, want bot id %q", got, want)
	}
	if got, want := members[0].Name, "Alice"; got != want {
		t.Fatalf("member name = %q, want %q", got, want)
	}
	if got, want := members[0].Role, "worker"; got != want {
		t.Fatalf("member role = %q, want %q", got, want)
	}
	if got, want := members[1].ID, "ou_external"; got != want {
		t.Fatalf("second member id = %q, want unmapped id %q", got, want)
	}
}

func TestFeishuListRoomMembersLetsFeishuValidateExternalRoomID(t *testing.T) {
	var gotRoomID string
	svc := NewService(map[string]AppConfig{
		"agent-manager": {AppID: "cli_manager", AppSecret: "manager-secret", AdminOpenID: "ou_admin"},
		"u-alice":       {AppID: "cli_alice", AppSecret: "alice-secret"},
	})
	svc.resolveBotInfo = testBotInfoResolver(t, map[string]string{
		"cli_manager": "ou_manager",
		"cli_alice":   "ou_alice",
	})
	svc.listChatMembers = func(_ context.Context, app AppConfig, _ map[string]AppConfig, roomID string) ([]im.User, error) {
		if got, want := app.AppID, "cli_manager"; got != want {
			t.Fatalf("list members app_id = %q, want %q", got, want)
		}
		gotRoomID = roomID
		return []im.User{{ID: "ou_alice", Name: "Alice"}, {ID: "ou_external", Name: "External"}}, nil
	}

	members, err := svc.ListRoomMembers("oc_external")
	if err != nil {
		t.Fatalf("ListRoomMembers() error = %v", err)
	}
	if got, want := gotRoomID, "oc_external"; got != want {
		t.Fatalf("list members room_id = %q, want %q", got, want)
	}
	if len(members) != 2 || members[0].ID != "u-alice" || members[1].ID != "ou_external" {
		t.Fatalf("members = %+v, want u-alice and preserved ou_external", members)
	}
}

func TestLocalFeishuUserIDsDoNotDependOnClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc := NewService()
		seen := map[string]bool{}
		for i := range 32 {
			user, err := svc.CreateUser(CreateUserRequest{Name: fmt.Sprint("local-", i)})
			if err != nil {
				t.Fatal(err)
			}
			if seen[user.ID] || !strings.HasPrefix(user.ID, "fsu-") {
				t.Fatalf("invalid id %q", user.ID)
			}
			seen[user.ID] = true
		}
	})
}
