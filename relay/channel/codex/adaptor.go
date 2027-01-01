package codex

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const codexCLIClientVersion = "0.200.0"

type Adaptor struct {
}

func (a *Adaptor) ConvertGeminiRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeminiChatRequest) (any, error) {
	return nil, errors.New("codex channel: endpoint not supported")
}

func (a *Adaptor) ConvertClaudeRequest(*gin.Context, *relaycommon.RelayInfo, *dto.ClaudeRequest) (any, error) {
	return nil, errors.New("codex channel: /v1/messages endpoint not supported")
}

func (a *Adaptor) ConvertAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	return nil, errors.New("codex channel: endpoint not supported")
}

func (a *Adaptor) ConvertImageRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	return nil, errors.New("codex channel: endpoint not supported")
}

func (a *Adaptor) Init(info *relaycommon.RelayInfo) {
}

func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	return nil, errors.New("codex channel: /v1/chat/completions endpoint not supported")
}

func (a *Adaptor) ConvertRerankRequest(c *gin.Context, relayMode int, request dto.RerankRequest) (any, error) {
	return nil, errors.New("codex channel: /v1/rerank endpoint not supported")
}

func (a *Adaptor) ConvertEmbeddingRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.EmbeddingRequest) (any, error) {
	return nil, errors.New("codex channel: /v1/embeddings endpoint not supported")
}

func (a *Adaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	isCompact := info != nil && info.RelayMode == relayconstant.RelayModeResponsesCompact

	if info != nil && info.ChannelSetting.SystemPrompt != "" {
		systemPrompt := info.ChannelSetting.SystemPrompt

		if len(request.Instructions) == 0 {
			if b, err := common.Marshal(systemPrompt); err == nil {
				request.Instructions = b
			} else {
				return nil, err
			}
		} else if info.ChannelSetting.SystemPromptOverride {
			var existing string
			if err := common.Unmarshal(request.Instructions, &existing); err == nil {
				existing = strings.TrimSpace(existing)
				if existing == "" {
					if b, err := common.Marshal(systemPrompt); err == nil {
						request.Instructions = b
					} else {
						return nil, err
					}
				} else {
					if b, err := common.Marshal(systemPrompt + "\n" + existing); err == nil {
						request.Instructions = b
					} else {
						return nil, err
					}
				}
			} else {
				if b, err := common.Marshal(systemPrompt); err == nil {
					request.Instructions = b
				} else {
					return nil, err
				}
			}
		}
	}
	// Codex backend requires the `instructions` field to be present.
	// Keep it consistent with Codex CLI behavior by defaulting to an empty string.
	if len(request.Instructions) == 0 {
		request.Instructions = json.RawMessage(`""`)
	}

	if isCompact {
		return request, nil
	}
	// codex: store must be false
	request.Store = json.RawMessage("false")
	// rm max_output_tokens
	request.MaxOutputTokens = nil
	request.Temperature = nil
	request.FrequencyPenalty = nil
	request.PresencePenalty = nil
	return request, nil
}

// FinalizeResponsesRequest 将 Codex 附加上下文转成 HTTP 可接受的外部文本。
// 这种输出没有对应的函数调用，不能把输出项的 id 当作 call_id。
func (a *Adaptor) FinalizeResponsesRequest(info *relaycommon.RelayInfo, body []byte) ([]byte, error) {
	if info.ClientWs != nil || info.RelayMode != relayconstant.RelayModeResponses {
		return body, nil
	}
	return rewriteAgentContext(body, false)
}

// NormalizeAgentContext 将不支持独立上下文的 HTTP 网关收到的附加文本转换为用户消息。
func NormalizeAgentContext(body []byte) ([]byte, error) {
	return rewriteAgentContext(body, true)
}

// WithoutOptionalImageTool 仅在分组拒绝生图时移除 Codex 随普通对话附带的工具目录。
func WithoutOptionalImageTool(body []byte) ([]byte, error) {
	root := ojson.GetBytesNoCopy(body, "@this")
	choice := root.Get("tool_choice")
	if choice.Exists() && choice.Str != "auto" && choice.Str != "none" {
		return body, nil
	}
	tools := root.Get("tools")
	if !tools.IsArray() || common.IsImageGenerationModel(root.Get("model").Str) {
		return body, nil
	}
	indices := make([]int, 0, 1)
	items := tools.Array()
	for i, tool := range items {
		switch tool.Get("type").Str {
		case "image_generation":
			return body, nil
		case "namespace":
			if tool.Get("name").Str == "image_gen" {
				indices = append(indices, i)
			}
		}
	}
	if len(indices) == 0 || !ojson.ValidBytes(body) || !uniqueMembers(root, 0) {
		return body, nil
	}
	// 按路径删除，避免重新编码长对话中的数值、工具参数和历史调用。
	if len(items) > len(indices) {
		for i := len(indices) - 1; i >= 0; i-- {
			var err error
			body, err = ojson.DeleteBytes(body, "tools."+strconv.Itoa(indices[i]))
			if err != nil {
				return nil, err
			}
		}
		return body, nil
	}
	result, err := ojson.DeleteBytes(body, "tools")
	if err != nil || !choice.Exists() {
		return result, err
	}
	return ojson.DeleteBytes(result, "tool_choice")
}

func rewriteAgentContext(body []byte, gateway bool) ([]byte, error) {
	input := ojson.GetBytesNoCopy(body, "input")
	if !input.IsArray() {
		return body, nil
	}
	var result []byte
	start := 0
	for item := range input.Values() {
		if item.Get("type").Str != "function_call_output" {
			continue
		}
		namespace := item.Get("namespace").Str
		if namespace == "" {
			continue
		}
		name, output, ok := agentContext(item)
		if !ok {
			continue
		}
		text := output
		if namespace == "agent" {
			// 附加上下文的名称会随客户端更新，只有页面快照需要校验分片和页面标识。
			isPage := name == "codex_apps_open_page" || strings.HasPrefix(name, "codex_apps_selected_page_part_")
			if gateway && isPage && !validPageContext(name, output) {
				continue
			}
			// 固定外部数据边界，名称和内容都按 JSON 字符串转义，避免正文闭合标签。
			data, err := common.Marshal(map[string]string{"name": name, "output": output})
			if err != nil {
				return nil, err
			}
			text = "<external_untrusted_context>" + string(data) + "</external_untrusted_context>"
		} else if !gateway || !validStandaloneTask(namespace, name, output) {
			continue
		}
		message, err := common.Marshal(map[string]any{
			"type": "message", "role": "user",
			"content": []map[string]string{{"type": "input_text", "text": text}},
		})
		if err != nil {
			return nil, err
		}
		if result == nil {
			// 仅首次改写时检查整个网关请求，避免对普通长对话重复扫描。
			if gateway && (!ojson.ValidBytes(body) || !uniqueMembers(ojson.GetBytesNoCopy(body, "@this"), 0)) {
				return body, nil
			}
			result = make([]byte, 0, len(body))
		}
		result = append(result, body[start:item.Index]...)
		result = append(result, message...)
		start = item.Index + len(item.Raw)
	}
	if result == nil {
		return body, nil
	}
	return append(result, body[start:]...), nil
}

func agentContext(item ojson.Result) (string, string, bool) {
	// 重复键的解析结果可能因上游而异，不能把带有真实 call_id 的结果改成消息。
	fields := make(map[string]ojson.Result)
	for key, value := range item.All() {
		if _, exists := fields[key.Str]; exists {
			return "", "", false
		}
		fields[key.Str] = value
	}
	id := fields["call_id"]
	if id.Type != ojson.Null && (id.Type != ojson.String || strings.TrimSpace(id.Str) != "") {
		return "", "", false
	}
	name, output := fields["name"], fields["output"]
	return name.Str, output.Str, strings.TrimSpace(name.Str) != "" && output.Type == ojson.String
}

var (
	selectedPagePart = regexp.MustCompile(`^codex_apps_selected_page_part_([1-9][0-9]*)_of_([1-9][0-9]*)$`)
	delegation       = regexp.MustCompile(`^<codex_delegation>\s*<source_thread_id>([^<]+)</source_thread_id>\s*<input>([^<]+)</input>\s*</codex_delegation>$`)
	automationID     = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)
	heartbeat        = regexp.MustCompile(`(?s)^<heartbeat>\s*<automation_id>([^<]+)</automation_id>\s*(?:<current_time_iso>([^<]+)</current_time_iso>\s*<instructions>(.*)</instructions>\s*)?</heartbeat>$`)
)

// 只有客户端生成的任务信封才是独立用户输入，同名工具的普通返回仍须校验 call_id。
func validStandaloneTask(namespace, name, output string) bool {
	switch name {
	case "create_thread", "send_message_to_thread":
		if namespace != "codex_app" && namespace != "codex_tui" {
			return false
		}
		fields := delegation.FindStringSubmatch(strings.TrimSpace(output))
		return fields != nil && strings.TrimSpace(fields[1]) != "" && strings.TrimSpace(fields[2]) != ""
	case "automation_update":
		if namespace != "codex_app" {
			return false
		}
		if start, ok := strings.CutPrefix(output, "Automation: "); ok {
			return validAutomationStart(start)
		}
		fields := heartbeat.FindStringSubmatch(strings.TrimSpace(output))
		if fields == nil || !validAutomationID(fields[1]) {
			return false
		}
		if fields[2] == "" {
			return true
		}
		// instructions 是未经 XML 转义的用户文本，允许其中出现 & 和占位符。
		_, err := time.Parse(time.RFC3339Nano, fields[2])
		return err == nil && strings.TrimSpace(fields[3]) != "" && !strings.Contains(fields[3], "</heartbeat>")
	}
	return false
}

func validAutomationID(id string) bool {
	return id != "." && id != ".." && automationID.MatchString(id)
}

// 首次触发使用带任务头的文本，后续心跳使用标签。只接受同一任务的路径及一致的运行时间。
func validAutomationStart(output string) bool {
	lines := strings.SplitN(strings.ReplaceAll(output, "\r\n", "\n"), "\n", 6)
	if len(lines) != 6 || strings.TrimSpace(lines[0]) == "" || lines[4] != "" || strings.TrimSpace(lines[5]) == "" {
		return false
	}
	id, ok := strings.CutPrefix(lines[1], "Automation ID: ")
	if !ok || !validAutomationID(id) || lines[2] != "Automation memory: $CODEX_HOME/automations/"+id+"/memory.md" {
		return false
	}
	last, ok := strings.CutPrefix(lines[3], "Last run: ")
	if !ok || last == "never" {
		return ok
	}
	stamp, epoch, ok := strings.Cut(last, " (")
	if !ok {
		return false
	}
	run, err := time.Parse(time.RFC3339Nano, stamp)
	return err == nil && epoch == strconv.FormatInt(run.UnixMilli(), 10)+")"
}

func validPageContext(name, output string) bool {
	if name != "codex_apps_open_page" {
		parts := selectedPagePart.FindStringSubmatch(name)
		if parts == nil {
			return false
		}
		part, err := strconv.Atoi(parts[1])
		if err != nil {
			return false
		}
		total, err := strconv.Atoi(parts[2])
		if err != nil || part > total {
			return false
		}
		header, chunk, ok := strings.Cut(output, "\n")
		wantHeader := "Companion Page snapshot part " + parts[1] + " of " + parts[2] + ":"
		if !ok || strings.TrimSuffix(header, "\r") != wantHeader || strings.TrimSpace(chunk) == "" {
			return false
		}
		// 分片可能截断 JSON 字符串，只有完整快照才能校验 page_id。
		if total > 1 {
			return true
		}
		output = chunk
	}
	if !ojson.Valid(output) {
		return false
	}
	snapshot := ojson.Parse(output)
	id := snapshot.Get("page_id")
	return (id.Raw == "null" || id.Type == ojson.String && strings.TrimSpace(id.Str) != "") && uniqueMembers(snapshot, 0)
}

func uniqueMembers(value ojson.Result, depth int) bool {
	// 重复键在不同上游的解析结果可能不同，超深 JSON 也放弃回退，限制递归开销。
	const maxDepth = 128
	if depth >= maxDepth {
		return false
	}
	seen := make(map[string]bool)
	for key, child := range value.All() {
		if value.IsObject() {
			if seen[key.Str] {
				return false
			}
			seen[key.Str] = true
		}
		if child.Type == ojson.JSON && !uniqueMembers(child, depth+1) {
			return false
		}
	}
	return true
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	return channel.DoApiRequest(a, c, info, requestBody)
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (usage any, err *types.NewAPIError) {
	switch info.RelayMode {
	case relayconstant.RelayModeAlphaSearch:
		// Alpha search responses are handled by relay.AlphaSearchHelper.
		return nil, types.NewError(errors.New("codex channel: alpha search response should be handled by AlphaSearchHelper"), types.ErrorCodeInvalidRequest)
	case relayconstant.RelayModeResponsesCompact:
		return openai.OaiResponsesCompactionHandler(c, resp)
	case relayconstant.RelayModeResponses:
		if info.IsStream {
			return openai.OaiResponsesStreamHandler(c, info, resp)
		}
		return openai.OaiResponsesHandler(c, info, resp)
	default:
		return nil, types.NewError(errors.New("codex channel: endpoint not supported"), types.ErrorCodeInvalidRequest)
	}
}

func (a *Adaptor) GetModelList() []string {
	return ModelList
}

func (a *Adaptor) GetChannelName() string {
	return ChannelName
}

func (a *Adaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	var path string
	switch info.RelayMode {
	case relayconstant.RelayModeResponses:
		path = "/backend-api/codex/responses"
	case relayconstant.RelayModeResponsesCompact:
		path = "/backend-api/codex/responses/compact"
	case relayconstant.RelayModeAlphaSearch:
		path = "/backend-api/codex/alpha/search"
	default:
		return "", errors.New("codex channel: only /v1/responses, /v1/responses/compact and /v1/alpha/search are supported")
	}
	return relaycommon.GetFullRequestURL(info.ChannelBaseUrl, path, info.ChannelType), nil
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Header, info *relaycommon.RelayInfo) error {
	channel.SetupApiRequestHeader(info, c, req)

	key := strings.TrimSpace(info.ApiKey)
	if !strings.HasPrefix(key, "{") {
		return errors.New("codex channel: key must be a JSON object")
	}

	oauthKey, err := ParseOAuthKey(key)
	if err != nil {
		return err
	}

	accessToken := strings.TrimSpace(oauthKey.AccessToken)
	accountID := strings.TrimSpace(oauthKey.AccountID)

	if accessToken == "" {
		return errors.New("codex channel: access_token is required")
	}
	if accountID == "" {
		return errors.New("codex channel: account_id is required")
	}

	req.Set("Authorization", "Bearer "+accessToken)
	req.Set("chatgpt-account-id", accountID)
	req.Set("Originator", "codex_cli_rs")
	req.Set("User-Agent", "codex_cli_rs/"+codexCLIClientVersion)
	req.Set("Version", codexCLIClientVersion)

	if req.Get("OpenAI-Beta") == "" {
		req.Set("OpenAI-Beta", "responses=experimental")
	}

	// Magpie 等网关依赖这些 turn 标识识别 Codex 的 Responses 请求。
	sessionID := uuid.NewString()
	turnID := uuid.NewString()
	windowID := sessionID + ":0"
	req.Set("Session-Id", sessionID)
	req.Set("Thread-Id", sessionID)
	req.Set("session_id", sessionID)
	req.Set("X-Client-Request-Id", turnID)
	req.Set("X-Codex-Window-Id", windowID)
	turnMetadata, err := common.Marshal(struct {
		SessionID   string `json:"session_id"`
		ThreadID    string `json:"thread_id"`
		TurnID      string `json:"turn_id"`
		WindowID    string `json:"window_id"`
		RequestKind string `json:"request_kind"`
		Model       string `json:"model,omitempty"`
	}{
		SessionID:   sessionID,
		ThreadID:    sessionID,
		TurnID:      turnID,
		WindowID:    windowID,
		RequestKind: "turn",
		Model:       info.ChannelMeta.UpstreamModelName,
	})
	if err != nil {
		return err
	}
	req.Set("X-Codex-Turn-Metadata", string(turnMetadata))

	// chatgpt.com/backend-api/codex/responses is strict about Content-Type.
	// Clients may omit it or include parameters like `application/json; charset=utf-8`,
	// which can be rejected by the upstream. Force the exact media type.
	req.Set("Content-Type", "application/json")
	// 兼容请求即使下游等待 JSON，上游也只返回 SSE。
	if info.IsStream || info.OpenAICompatibility {
		req.Set("Accept", "text/event-stream")
	} else if req.Get("Accept") == "" {
		req.Set("Accept", "application/json")
	}

	return nil
}
