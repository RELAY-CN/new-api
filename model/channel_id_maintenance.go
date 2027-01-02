package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const channelIDReorderOptionKey = "global.chat_completions_to_responses_policy"
const channelIDMaintenanceOptionKey = "internal.channel_id_maintenance"

var channelIDReorderOptionKeys = []string{channelIDReorderOptionKey, "monitor_setting.channel_test_targets", "monitor_setting.fingerprint_test_targets"}
var channelIDMaintenanceMu sync.Mutex

var ErrChannelIDReorderBlocked = errors.New("channel id reorder is blocked by preflight")

type ChannelIDReorderChange struct {
	OldID int `json:"old_id"`
	NewID int `json:"new_id"`
}

type ChannelIDReorderIssue struct {
	Storage   string `json:"storage"`
	Table     string `json:"table"`
	RowID     string `json:"row_id,omitempty"`
	Path      string `json:"path,omitempty"`
	ChannelID int    `json:"channel_id"`
}

type ChannelIDReorderPreview struct {
	ChannelCount int                      `json:"channel_count"`
	Changes      []ChannelIDReorderChange `json:"changes"`
	Issues       []ChannelIDReorderIssue  `json:"issues"`
	Blockers     []string                 `json:"blockers"`
	CanExecute   bool                     `json:"can_execute"`
}

type ChannelIDReorderResult struct {
	ChannelCount    int                      `json:"channel_count"`
	Changes         []ChannelIDReorderChange `json:"changes"`
	SequenceReset   bool                     `json:"sequence_reset"`
	SequenceError   string                   `json:"sequence_error,omitempty"`
	Completed       bool                     `json:"completed"`
	CompletionError string                   `json:"completion_error,omitempty"`
}

type channelIDColumn struct {
	table  string
	column string
}

var channelIDColumns = []channelIDColumn{
	{table: "abilities", column: "channel_id"},
	{table: "tasks", column: "channel_id"},
	{table: "midjourneys", column: "channel_id"},
	{table: "midjourneys", column: "billing_channel_id"},
	{table: "quota_data", column: "channel_id"},
	{table: "logs", column: "channel_id"},
}

type channelIDJSONRow struct {
	RowID   int64  `gorm:"column:id;primaryKey"`
	Payload string `gorm:"column:payload"`
}

func PreviewChannelIDReorder(ctx context.Context) (ChannelIDReorderPreview, error) {
	if err := validateChannelIDReorderDatabase(); err != nil {
		return ChannelIDReorderPreview{
			Changes: []ChannelIDReorderChange{}, Issues: []ChannelIDReorderIssue{},
			Blockers: []string{err.Error()},
		}, nil
	}
	db := DB.WithContext(ctx)
	preview, err := buildChannelIDReorderPreview(db)
	if !ChannelIDMaintenanceMode() {
		preview.Blockers = append(preview.Blockers, "Restart a single instance with CHANNEL_ID_MAINTENANCE_MODE=true after stopping all other instances")
	}
	if err == nil {
		if checkErr := ensureNoActiveChannelIDWriters(db); checkErr != nil {
			preview.Blockers = append(preview.Blockers, checkErr.Error())
		}
	}
	preview.CanExecute = err == nil && len(preview.Blockers) == 0 && len(preview.Issues) == 0
	return preview, err
}

func ReorderChannelIDs() (ChannelIDReorderResult, error) {
	channelIDMaintenanceMu.Lock()
	defer channelIDMaintenanceMu.Unlock()
	if !ChannelIDMaintenanceMode() {
		return ChannelIDReorderResult{}, fmt.Errorf("%w: maintenance mode is required", ErrChannelIDReorderBlocked)
	}
	if err := validateChannelIDReorderDatabase(); err != nil {
		return ChannelIDReorderResult{}, err
	}
	var result ChannelIDReorderResult
	// 启动登记和迁移竞争同一行锁。屏障随数据一起提交，迁移回滚不会把普通节点永久锁在门外。
	err := DB.Transaction(func(tx *gorm.DB) error {
		if _, err := lockChannelIDMaintenance(tx); err != nil {
			return err
		}
		if err := ensureNoActiveChannelIDWriters(tx); err != nil {
			return err
		}
		if err := tx.Model(&Option{}).Where(map[string]any{"key": channelIDMaintenanceOptionKey}).Update("value", "1").Error; err != nil {
			return err
		}
		preview, mapping, err := buildChannelIDReorderPreviewWithMapping(tx)
		if err != nil {
			return err
		}
		if len(preview.Blockers) > 0 || len(preview.Issues) > 0 {
			return fmt.Errorf("%w: %s", ErrChannelIDReorderBlocked, strings.Join(channelIDReorderReasons(preview), "; "))
		}
		if err := moveChannelsToTemporaryIDs(tx, mapping); err != nil {
			return err
		}
		if err := updateChannelIDColumns(tx, mapping); err != nil {
			return err
		}
		if err := updateChannelIDJSON(tx, mapping); err != nil {
			return err
		}
		if err := moveTemporaryChannelsToFinalIDs(tx, mapping); err != nil {
			return err
		}
		// MySQL DDL 隐式提交，必须在数据事务提交后重置；另外两种引擎在事务内完成。
		if !common.UsingMainDatabase(common.DatabaseTypeMySQL) {
			if err := resetChannelIDSequence(tx, preview.ChannelCount); err != nil {
				return err
			}
		}
		if tx.Migrator().HasTable(&AuthFlow{}) {
			// 密钥查看授权绑定旧数字 ID，迁移后失效以避免授权转移到另一个渠道。
			if err := tx.Where("purpose = ?", AuthFlowPurposeSecurityProof).Delete(&AuthFlow{}).Error; err != nil {
				return err
			}
		}
		result.ChannelCount = preview.ChannelCount
		result.Changes = preview.Changes
		for _, topic := range []string{SyncTopicChannels, SyncTopicChannelIDs, SyncTopicOptions} {
			if err := bumpSyncTopic(tx, topic); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return ChannelIDReorderResult{}, err
	}
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		if err := resetChannelIDSequence(DB, result.ChannelCount); err != nil {
			result.SequenceError = err.Error()
			return result, nil
		}
	}
	result.SequenceReset = true
	return result, nil
}

// ChannelIDMaintenanceMode 只允许专门启动的维护进程改号，禁止在线重排。
func ChannelIDMaintenanceMode() bool { return os.Getenv("CHANNEL_ID_MAINTENANCE_MODE") == "true" }

func lockChannelIDMaintenance(tx *gorm.DB) (string, error) {
	option := Option{Key: channelIDMaintenanceOptionKey, Value: "0"}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&option).Error; err != nil {
		return "", err
	}
	if err := tx.Model(&option).Update("value", gorm.Expr("value")).Error; err != nil {
		return "", err
	}
	if err := lockForUpdate(tx).First(&option).Error; err != nil {
		return "", err
	}
	return option.Value, nil
}

func ensureNoActiveChannelIDWriters(db *gorm.DB) error {
	var count int64
	if err := db.Model(&SystemInstance{}).Where("last_seen_at >= ?", common.GetTimestamp()-SystemInstanceStaleAfterSeconds).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("%w: stop all normal instances and wait 90 seconds before reordering channel IDs", ErrChannelIDReorderBlocked)
	}
	return nil
}

// RegisterChannelIDWriter 与维护屏障使用同一行锁，在启动后台任务之前登记节点。
func RegisterChannelIDWriter() error {
	if ChannelIDMaintenanceMode() {
		return nil
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		value, err := lockChannelIDMaintenance(tx)
		if err != nil {
			return err
		}
		if value != "0" {
			return fmt.Errorf("channel ID maintenance is incomplete; restart in maintenance mode and retry")
		}
		name := common.GetNodeIdentity().Name
		if name == "" {
			name, err = os.Hostname()
			if err != nil {
				return err
			}
		}
		now := common.GetTimestamp()
		return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "node_name"}}, DoUpdates: clause.AssignmentColumns([]string{"last_seen_at", "started_at"})}).Create(&SystemInstance{NodeName: name, LastSeenAt: now, StartedAt: common.StartTime}).Error
	})
}

// FinishChannelIDMaintenance 在历史、序列和共享缓存均已处理后才解除持久屏障。
func FinishChannelIDMaintenance() error {
	return DB.Model(&Option{}).Where(map[string]any{"key": channelIDMaintenanceOptionKey}).Update("value", "0").Error
}

// CheckChannelIDMaintenanceBarrier must run before startup migrations so a normal
// instance cannot alter the schema after channel IDs were committed but maintenance failed.
func CheckChannelIDMaintenanceBarrier() error {
	if ChannelIDMaintenanceMode() || DB == nil || !DB.Migrator().HasTable(&Option{}) {
		return nil
	}
	var option Option
	err := DB.Where(map[string]any{"key": channelIDMaintenanceOptionKey}).First(&option).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if option.Value != "0" {
		return fmt.Errorf("channel ID maintenance is incomplete; restart in maintenance mode and retry")
	}
	return nil
}

func validateChannelIDReorderDatabase() error {
	if DB == nil {
		return fmt.Errorf("main database is unavailable")
	}
	if LOG_DB == nil {
		return fmt.Errorf("log database is unavailable")
	}
	if LOG_DB != DB || common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return fmt.Errorf("channel id reorder requires the log database to share the main database transaction")
	}
	return nil
}

func buildChannelIDReorderPreview(db *gorm.DB) (ChannelIDReorderPreview, error) {
	preview, _, err := buildChannelIDReorderPreviewWithMapping(db)
	return preview, err
}

func buildChannelIDReorderPreviewWithMapping(db *gorm.DB) (ChannelIDReorderPreview, map[int]int, error) {
	preview := ChannelIDReorderPreview{Changes: []ChannelIDReorderChange{}, Issues: []ChannelIDReorderIssue{}, Blockers: []string{}}
	mapping, changes, err := loadChannelIDMapping(db)
	if err != nil {
		return preview, nil, err
	}
	preview.ChannelCount = len(mapping)
	preview.Changes = changes
	if err := inspectChannelIDColumns(db, mapping, &preview); err != nil {
		return preview, nil, err
	}
	if err := inspectChannelIDJSON(db, mapping, &preview); err != nil {
		return preview, nil, err
	}
	// 已归档的负数 ID 保持不变；新发现的孤儿历史使用更小的负数，永不与后续自增 ID 冲突。
	nextArchiveID := -1
	for id := range mapping {
		if id <= nextArchiveID {
			nextArchiveID = id - 1
		}
	}
	for _, id := range sortedChannelIDs(mapping) {
		if mapping[id] == 0 {
			mapping[id] = nextArchiveID
			preview.Changes = append(preview.Changes, ChannelIDReorderChange{OldID: id, NewID: nextArchiveID})
			nextArchiveID--
		}
	}
	preview.CanExecute = len(preview.Blockers) == 0 && len(preview.Issues) == 0
	return preview, mapping, nil
}

func loadChannelIDMapping(db *gorm.DB) (map[int]int, []ChannelIDReorderChange, error) {
	var rows []struct {
		ID int `gorm:"column:id"`
	}
	if err := db.Model(&Channel{}).Select("id").Order("id ASC").Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	mapping := make(map[int]int, len(rows))
	changes := make([]ChannelIDReorderChange, 0, len(rows))
	for index, row := range rows {
		if row.ID <= 0 {
			return nil, nil, fmt.Errorf("channel id must be positive: %d", row.ID)
		}
		if _, exists := mapping[row.ID]; exists {
			return nil, nil, fmt.Errorf("duplicate channel id: %d", row.ID)
		}
		newID := index + 1
		mapping[row.ID] = newID
		if row.ID != newID {
			changes = append(changes, ChannelIDReorderChange{OldID: row.ID, NewID: newID})
		}
	}
	return mapping, changes, nil
}

func inspectChannelIDColumns(db *gorm.DB, mapping map[int]int, preview *ChannelIDReorderPreview) error {
	for _, spec := range channelIDColumns {
		if !db.Migrator().HasTable(spec.table) {
			continue
		}
		var ids []int
		if err := db.Table(spec.table).Select(spec.column).Where(spec.column+" <> ?", 0).Distinct().Pluck(spec.column, &ids).Error; err != nil {
			return err
		}
		for _, id := range ids {
			if _, ok := mapping[id]; !ok {
				if id < 0 {
					mapping[id] = id
				} else {
					mapping[id] = 0
				}
			}
		}
	}
	return nil
}

func rewriteChannelOption(option Option, mapping map[int]int) (string, bool, []ChannelIDReorderIssue, error) {
	if option.Key == channelIDReorderOptionKey {
		if option.Value == "" {
			return "", false, nil, nil
		}
		return rewriteChannelJSON(option.Value, mapping, false)
	}
	targets, err := operation_setting.ParseChannelTestTargets(option.Value)
	if err != nil {
		return "", false, nil, err
	}
	// 定时配置只引用现存渠道。已删除渠道不能变成负数归档 ID，也不能指向复用旧 ID 的渠道。
	changed := false
	for i, target := range targets {
		id := mapping[target.ChannelID]
		changed = changed || id != target.ChannelID
		targets[i].ChannelID = id
	}
	if !changed {
		return option.Value, false, nil, nil
	}
	targets = slices.DeleteFunc(targets, func(target operation_setting.ChannelTestTarget) bool { return target.ChannelID <= 0 })
	encoded, err := common.Marshal(targets)
	return string(encoded), true, nil, err
}

func inspectChannelIDJSON(db *gorm.DB, mapping map[int]int, preview *ChannelIDReorderPreview) error {
	if db.Migrator().HasTable("options") {
		var options []Option
		if err := db.Where(map[string]any{"key": channelIDReorderOptionKeys}).Find(&options).Error; err != nil {
			return err
		}
		for _, option := range options {
			_, _, issues, err := rewriteChannelOption(option, mapping)
			if err != nil {
				return fmt.Errorf("options %s: %w", option.Key, err)
			}
			for _, issue := range issues {
				issue.Storage, issue.Table, issue.RowID = "database", "options", option.Key
				appendChannelIDIssue(preview, issue)
			}
		}
	}
	if db.Migrator().HasTable("auth_flows") {
		if err := inspectChannelJSONRows(db, "auth_flows", "id", "payload", mapping, false, preview); err != nil {
			return err
		}
	}
	if db.Migrator().HasTable("logs") {
		if err := inspectChannelJSONRows(db, "logs", "id", "other", mapping, false, preview); err != nil {
			return err
		}
	}
	if db.Migrator().HasTable("audit_logs") {
		if err := inspectChannelJSONRows(db, "audit_logs", "id", "other", mapping, true, preview); err != nil {
			return err
		}
	}
	return nil
}

func inspectChannelJSONRows(db *gorm.DB, table, idColumn, payloadColumn string, mapping map[int]int, audit bool, preview *ChannelIDReorderPreview) error {
	var rows []channelIDJSONRow
	query := db.Table(table).Select(idColumn + ", " + payloadColumn + " AS payload").Where(payloadColumn + " IS NOT NULL")
	if table == "auth_flows" {
		query = query.Where("purpose = ?", AuthFlowPurposePluginLogin)
	}
	result := query.FindInBatches(&rows, 500, func(_ *gorm.DB, _ int) error {
		for _, row := range rows {
			if row.Payload == "" {
				continue
			}
			_, _, issues, err := rewriteChannelJSON(row.Payload, mapping, audit)
			if err != nil {
				return fmt.Errorf("%s row %d: %w", table, row.RowID, err)
			}
			for _, issue := range issues {
				issue.Storage, issue.Table, issue.RowID = "database", table, strconv.FormatInt(row.RowID, 10)
				appendChannelIDIssue(preview, issue)
			}
		}
		return nil
	})
	return result.Error
}

func appendChannelIDIssue(preview *ChannelIDReorderPreview, issue ChannelIDReorderIssue) {
	const maxIssues = 50
	if len(preview.Issues) < maxIssues {
		preview.Issues = append(preview.Issues, issue)
	}
}

func channelIDReorderReasons(preview ChannelIDReorderPreview) []string {
	reasons := slices.Clone(preview.Blockers)
	if len(preview.Issues) > 0 {
		reasons = append(reasons, fmt.Sprintf("found %d historical channel references without a mapping", len(preview.Issues)))
	}
	return reasons
}

func moveChannelsToTemporaryIDs(tx *gorm.DB, mapping map[int]int) error {
	ids := sortedChannelIDs(mapping)
	for _, oldID := range ids {
		if oldID <= 0 || mapping[oldID] <= 0 || oldID == mapping[oldID] {
			continue
		}
		if err := tx.Model(&Channel{}).Where("id = ?", oldID).Update("id", -oldID).Error; err != nil {
			return err
		}
	}
	return nil
}

func moveTemporaryChannelsToFinalIDs(tx *gorm.DB, mapping map[int]int) error {
	ids := sortedChannelIDs(mapping)
	for _, oldID := range ids {
		if oldID <= 0 || mapping[oldID] <= 0 || oldID == mapping[oldID] {
			continue
		}
		if err := tx.Model(&Channel{}).Where("id = ?", -oldID).Update("id", mapping[oldID]).Error; err != nil {
			return err
		}
	}
	return nil
}

func sortedChannelIDs(mapping map[int]int) []int {
	ids := make([]int, 0, len(mapping))
	for id := range mapping {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

func updateChannelIDColumns(tx *gorm.DB, mapping map[int]int) error {
	for _, spec := range channelIDColumns {
		if !tx.Migrator().HasTable(spec.table) {
			continue
		}
		for _, oldID := range sortedChannelIDs(mapping) {
			newID := mapping[oldID]
			if oldID == newID {
				continue
			}
			if err := tx.Table(spec.table).Where(spec.column+" = ?", oldID).Update(spec.column, newID).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func updateChannelIDJSON(tx *gorm.DB, mapping map[int]int) error {
	if tx.Migrator().HasTable("options") {
		var options []Option
		if err := tx.Where(map[string]any{"key": channelIDReorderOptionKeys}).Find(&options).Error; err != nil {
			return err
		}
		for _, option := range options {
			rewritten, changed, issues, err := rewriteChannelOption(option, mapping)
			if err != nil {
				return err
			}
			if len(issues) > 0 {
				return fmt.Errorf("%w: options contain unmapped channel references", ErrChannelIDReorderBlocked)
			}
			if changed {
				if err := tx.Model(&option).Update("value", rewritten).Error; err != nil {
					return err
				}
			}
		}
	}
	if err := rewriteChannelJSONRows(tx, "auth_flows", "id", "payload", mapping, false); err != nil {
		return err
	}
	if err := rewriteChannelJSONRows(tx, "logs", "id", "other", mapping, false); err != nil {
		return err
	}
	return rewriteChannelJSONRows(tx, "audit_logs", "id", "other", mapping, true)
}

func rewriteChannelJSONRows(tx *gorm.DB, table, idColumn, payloadColumn string, mapping map[int]int, audit bool) error {
	if !tx.Migrator().HasTable(table) {
		return nil
	}
	var rows []channelIDJSONRow
	query := tx.Table(table).Select(idColumn + ", " + payloadColumn + " AS payload").Where(payloadColumn + " IS NOT NULL")
	if table == "auth_flows" {
		query = query.Where("purpose = ?", AuthFlowPurposePluginLogin)
	}
	result := query.FindInBatches(&rows, 500, func(batchTx *gorm.DB, _ int) error {
		for _, row := range rows {
			if row.Payload == "" {
				continue
			}
			rewritten, changed, issues, err := rewriteChannelJSON(row.Payload, mapping, audit)
			if err != nil {
				return err
			}
			if len(issues) > 0 {
				return fmt.Errorf("%w: %s row %d contains unmapped channel references", ErrChannelIDReorderBlocked, table, row.RowID)
			}
			if changed {
				if err := batchTx.Table(table).Where(idColumn+" = ?", row.RowID).Update(payloadColumn, rewritten).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	return result.Error
}

func rewriteChannelJSON(value string, mapping map[int]int, audit bool) (string, bool, []ChannelIDReorderIssue, error) {
	var root map[string]common.RawMessage
	if err := common.UnmarshalJsonStr(value, &root); err != nil {
		return "", false, nil, err
	}
	changed, issues, err := rewriteChannelJSONObject(root, mapping, "")
	if err != nil {
		return "", false, nil, err
	}
	if audit {
		for _, key := range []string{"op", "audit_info"} {
			if len(root[key]) == 0 {
				continue
			}
			var entry map[string]common.RawMessage
			if err := common.Unmarshal(root[key], &entry); err != nil {
				return "", false, nil, err
			}
			var action, route string
			_ = common.Unmarshal(entry["action"], &action)
			_ = common.Unmarshal(entry["route"], &route)
			if !strings.HasPrefix(action, "channel.") && !strings.HasPrefix(route, "/api/channel/") {
				continue
			}
			var params map[string]common.RawMessage
			if len(entry["params"]) == 0 {
				continue
			}
			if err := common.Unmarshal(entry["params"], &params); err != nil {
				return "", false, nil, err
			}
			entryChanged := false
			for _, field := range []string{"id", "sourceId"} {
				raw, exists := params[field]
				if !exists {
					continue
				}
				newRaw, scalarChanged, issue, err := remapChannelScalar(raw, mapping, key+".params."+field)
				if err != nil {
					return "", false, nil, err
				}
				if issue != nil {
					issues = append(issues, *issue)
				}
				if scalarChanged {
					params[field] = newRaw
					entryChanged = true
					if key == "audit_info" && field == "id" {
						var oldID, newID, path string
						_ = common.Unmarshal(raw, &oldID)
						_ = common.Unmarshal(newRaw, &newID)
						_ = common.Unmarshal(entry["path"], &path)
						if oldID != "" {
							routeParts, pathParts := strings.Split(route, "/"), strings.Split(path, "/")
							if len(routeParts) == len(pathParts) {
								for i, part := range routeParts {
									if part == ":id" && pathParts[i] == oldID {
										pathParts[i] = newID
									}
								}
								entry["path"], _ = common.Marshal(strings.Join(pathParts, "/"))
							}
						}
					}
				}
			}
			if entryChanged {
				entry["params"], err = common.Marshal(params)
				if err != nil {
					return "", false, nil, err
				}
				root[key], err = common.Marshal(entry)
				if err != nil {
					return "", false, nil, err
				}
				changed = true
			}
		}
	}
	if !changed {
		return value, false, issues, nil
	}
	encoded, err := common.Marshal(root)
	if err != nil {
		return "", false, nil, err
	}
	return string(encoded), true, issues, nil
}

func rewriteChannelJSONObject(values map[string]common.RawMessage, mapping map[int]int, prefix string) (bool, []ChannelIDReorderIssue, error) {
	changed := false
	issues := []ChannelIDReorderIssue{}
	for key, raw := range values {
		path := key
		if prefix != "" {
			path = prefix + "." + key
		}
		switch key {
		case "channel_id", "channelId", "channelID", "billing_channel_id":
			newRaw, scalarChanged, issue, err := remapChannelScalar(raw, mapping, path)
			if err != nil {
				return false, nil, err
			}
			if issue != nil {
				issues = append(issues, *issue)
			} else if scalarChanged {
				values[key] = newRaw
				changed = true
			}
		case "channel_ids", "channelIds", "use_channel":
			newRaw, arrayChanged, arrayIssues, err := remapChannelArray(raw, mapping, path)
			if err != nil {
				return false, nil, err
			}
			issues = append(issues, arrayIssues...)
			if arrayChanged {
				values[key] = newRaw
				changed = true
			}
		default:
			newRaw, childChanged, childIssues, err := rewriteChannelJSONValue(raw, mapping, path)
			if err != nil {
				return false, nil, err
			}
			issues = append(issues, childIssues...)
			if childChanged {
				values[key] = newRaw
				changed = true
			}
		}
	}
	return changed, issues, nil
}

func rewriteChannelJSONValue(raw common.RawMessage, mapping map[int]int, path string) (common.RawMessage, bool, []ChannelIDReorderIssue, error) {
	// 日志中的绝大部分字段是标量，只有容器才可能嵌套渠道引用。
	kind := common.GetJsonType(raw)
	if kind == "object" {
		var object map[string]common.RawMessage
		if err := common.Unmarshal(raw, &object); err != nil {
			return raw, false, nil, err
		}
		changed, issues, err := rewriteChannelJSONObject(object, mapping, path)
		if err != nil || !changed {
			return raw, false, issues, err
		}
		encoded, err := common.Marshal(object)
		return encoded, true, issues, err
	}
	if kind != "array" {
		return raw, false, nil, nil
	}
	var array []common.RawMessage
	if err := common.Unmarshal(raw, &array); err != nil {
		return raw, false, nil, err
	}
	changed := false
	issues := []ChannelIDReorderIssue{}
	for index, item := range array {
		newItem, itemChanged, itemIssues, err := rewriteChannelJSONValue(item, mapping, fmt.Sprintf("%s[%d]", path, index))
		if err != nil {
			return raw, false, nil, err
		}
		issues = append(issues, itemIssues...)
		if itemChanged {
			array[index] = newItem
			changed = true
		}
	}
	if !changed {
		return raw, false, issues, nil
	}
	encoded, err := common.Marshal(array)
	return encoded, true, issues, err
}

func remapChannelArray(raw common.RawMessage, mapping map[int]int, path string) (common.RawMessage, bool, []ChannelIDReorderIssue, error) {
	var values []common.RawMessage
	if err := common.Unmarshal(raw, &values); err != nil {
		return nil, false, nil, err
	}
	changed := false
	issues := []ChannelIDReorderIssue{}
	for index, value := range values {
		newRaw, itemChanged, issue, err := remapChannelScalar(value, mapping, fmt.Sprintf("%s[%d]", path, index))
		if err != nil {
			return nil, false, nil, err
		}
		if issue != nil {
			issues = append(issues, *issue)
		} else if itemChanged {
			values[index] = newRaw
			changed = true
		}
	}
	if !changed {
		return raw, false, issues, nil
	}
	encoded, err := common.Marshal(values)
	return encoded, true, issues, err
}

func remapChannelScalar(raw common.RawMessage, mapping map[int]int, path string) (common.RawMessage, bool, *ChannelIDReorderIssue, error) {
	var id int
	if err := common.Unmarshal(raw, &id); err == nil {
		if id == 0 {
			return raw, false, nil, nil
		}
		newID, ok := mapping[id]
		if !ok {
			if id < 0 {
				mapping[id] = id
			} else {
				mapping[id] = 0
			}
			return raw, false, nil, nil
		}
		if id == newID {
			return raw, false, nil, nil
		}
		encoded, err := common.Marshal(newID)
		return encoded, true, nil, err
	}
	var text string
	if err := common.Unmarshal(raw, &text); err != nil {
		return raw, false, nil, nil
	}
	id, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || id == 0 {
		return raw, false, nil, nil
	}
	newID, ok := mapping[id]
	if !ok {
		if id < 0 {
			mapping[id] = id
		} else {
			mapping[id] = 0
		}
		return raw, false, nil, nil
	}
	if id == newID {
		return raw, false, nil, nil
	}
	encoded, err := common.Marshal(strconv.Itoa(newID))
	return encoded, true, nil, err
}

func resetChannelIDSequence(db *gorm.DB, channelCount int) error {
	if channelCount < 0 {
		return fmt.Errorf("invalid channel count")
	}
	switch {
	case common.UsingMainDatabase(common.DatabaseTypeSQLite):
		result := db.Exec("UPDATE sqlite_sequence SET seq = ? WHERE name = ?", channelCount, "channels")
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 && channelCount > 0 {
			return db.Exec("INSERT INTO sqlite_sequence(name, seq) VALUES (?, ?)", "channels", channelCount).Error
		}
		return nil
	case common.UsingMainDatabase(common.DatabaseTypeMySQL):
		// MySQL does not accept bind parameters for this DDL. The value is an
		// internally computed non-negative count, so formatting it is safe.
		return db.Exec(fmt.Sprintf("ALTER TABLE channels AUTO_INCREMENT = %d", channelCount+1)).Error
	case common.UsingMainDatabase(common.DatabaseTypePostgreSQL):
		var sequence string
		if err := db.Raw("SELECT quote_ident(n.nspname) || '.' || quote_ident(c.relname) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.oid = pg_get_serial_sequence('channels', 'id')::regclass").Scan(&sequence).Error; err != nil {
			return err
		}
		if sequence == "" {
			return fmt.Errorf("channel ID sequence not found")
		}
		return db.Exec(fmt.Sprintf("ALTER SEQUENCE %s RESTART WITH %d", sequence, channelCount+1)).Error
	default:
		return fmt.Errorf("unsupported database type for channel sequence reset")
	}
}
