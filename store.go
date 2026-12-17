// TaskStore 是「简单 Todolist」的 SQLite 数据访问层。
//
// 与 Node Web 版和 .NET 桌面版共用同一 tasks 表结构：
//
//	id          INTEGER PRIMARY KEY AUTOINCREMENT
//	title       TEXT    NOT NULL（去首尾空格后 1～100 字符）
//	completed   INTEGER NOT NULL DEFAULT 0（0/1）
//	created_at TEXT    NOT NULL（ISO8601，默认 now）
//	updated_at TEXT    NOT NULL（由触发器统一维护）
//
//	v2 追加的可空列：due_on（本地日期 YYYY-MM-DD）、priority（high/medium/low）、
//	notes（自由文本）。结构版本记录在 PRAGMA user_version 中并幂等迁移，
//	旧版客户端忽略这些列仍可正常工作。
//
// updated_at 由 trg_tasks_updated_at 触发器维护，应用层不重复写入。
// 另有 settings 键值表保存窗口/托盘等应用设置，不影响 tasks 表兼容性。
// 所有语句均为参数化查询；默认路径 %APPDATA%\SimpleTodolist\data\todolist.db，
// 与 .NET 桌面版一致，现有数据可无缝继承。
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/sqlite"
)

// Task 是一条待办事项。
//
// DueOn、Priority、Notes 是 v2 追加的可空列：旧版客户端读写时忽略它们，
// 数据仍可互通。DueOn 为本地日期 YYYY-MM-DD，空串表示无截止日期；
// Priority 取 high、medium、low 或空串；Notes 为自由文本。
type Task struct {
	ID        int64    `json:"id"`
	Title     string   `json:"title"`
	Completed bool     `json:"completed"`
	DueOn     string   `json:"dueOn"`
	Priority  string   `json:"priority"`
	Notes     string   `json:"notes"`
	Tags      []string `json:"tags"`
	ListID    int64    `json:"listId"`   // 0 表示收件箱（tasks.list_id 为 NULL）
	ListName  string   `json:"listName"` // 清单名，便于列表直接显示
	ParentID  int64    `json:"parentId"` // 0 表示顶层任务，否则为父任务 ID
	// SubtaskTotal/SubtaskDone 是派生的子任务计数，不写入数据库。
	SubtaskTotal int    `json:"subtaskTotal"`
	SubtaskDone  int    `json:"subtaskDone"`
	CreatedAt    string `json:"createdAt"`
	UpdatedAt    string `json:"updatedAt"`
}

// TaskList 是一个清单（项目）。收件箱是 list_id 为 NULL 的虚拟清单。
type TaskList struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// 保留的清单名：收件箱是虚拟清单，全部清单是筛选入口。
const (
	ListInboxName = "收件箱"
	ListAllName   = "全部清单"
)

// 优先级取值。
const (
	PriorityHigh   = "high"
	PriorityMedium = "medium"
	PriorityLow    = "low"
)

// maxTags 是单个任务可带的标签数，maxTagLen 是标签的最大字符数。
const (
	maxTags   = 10
	maxTagLen = 20
)

// TaskInput 是可写入的任务字段。
type TaskInput struct {
	Title    string
	DueOn    string
	Priority string
	Notes    string
	Tags     []string
	ListID   int64 // 0 表示收件箱
	ParentID int64 // 0 表示顶层任务
}

// Stats 汇总未完成与已完成数量。
type Stats struct {
	Active    int `json:"active"`
	Completed int `json:"completed"`
}

// Filter 选择要列出的任务。
type Filter string

// 筛选值。
const (
	FilterAll       Filter = "all"
	FilterActive    Filter = "active"
	FilterCompleted Filter = "completed"
)

// ErrNotFound 表示任务不存在。
var ErrNotFound = errors.New("任务不存在")

const (
	// schemaVersion 是当前应用写入 PRAGMA user_version 的版本号。
	// v1：基础表、索引与触发器；v2：due_on、priority、notes 三个可空列；
	// v3：tags 与 task_tags 关联表（不改动 tasks，旧客户端无感）；
	// v4：lists 表与 tasks.list_id 可空外键（旧客户端忽略该列）；
	// v5：tasks.parent_id 可空自引用（子任务，旧客户端忽略该列）。
	schemaVersion = 5

	columns = "id, title, completed, due_on, priority, notes, list_id, parent_id, created_at, updated_at"
	// 与 src/schema.sql 保持一致；Execute 一次只接受一条语句，故拆为多条。
	sqlCreateTable = `CREATE TABLE IF NOT EXISTS tasks (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    title       TEXT    NOT NULL
                CHECK (length(trim(title)) BETWEEN 1 AND 100),
    completed   INTEGER NOT NULL DEFAULT 0
                CHECK (completed IN (0, 1)),
    created_at  TEXT    NOT NULL
                DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    updated_at  TEXT    NOT NULL
                DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
)`
	sqlCreateSettings = `CREATE TABLE IF NOT EXISTS settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
)`
	sqlIndexCompleted = `CREATE INDEX IF NOT EXISTS idx_tasks_completed ON tasks(completed)`
	sqlIndexCreatedAt = `CREATE INDEX IF NOT EXISTS idx_tasks_created_at ON tasks(created_at DESC)`
	sqlIndexDueOn     = `CREATE INDEX IF NOT EXISTS idx_tasks_due_on ON tasks(due_on)`
	sqlCreateTags     = `CREATE TABLE IF NOT EXISTS tags (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT    NOT NULL UNIQUE
               CHECK (length(trim(name)) BETWEEN 1 AND 20)
)`
	sqlCreateTaskTags = `CREATE TABLE IF NOT EXISTS task_tags (
    task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    tag_id  INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    PRIMARY KEY (task_id, tag_id)
)`
	sqlIndexTaskTags = `CREATE INDEX IF NOT EXISTS idx_task_tags_tag ON task_tags(tag_id)`
	sqlCreateLists   = `CREATE TABLE IF NOT EXISTS lists (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT    NOT NULL UNIQUE
               CHECK (length(trim(name)) BETWEEN 1 AND 20),
    created_at TEXT    NOT NULL
               DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
)`
	sqlIndexTaskList   = `CREATE INDEX IF NOT EXISTS idx_tasks_list_id ON tasks(list_id)`
	sqlIndexTaskParent = `CREATE INDEX IF NOT EXISTS idx_tasks_parent_id ON tasks(parent_id)`
	sqlTriggerUpdated  = `CREATE TRIGGER IF NOT EXISTS trg_tasks_updated_at
AFTER UPDATE ON tasks
FOR EACH ROW
BEGIN
    UPDATE tasks
    SET updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')
    WHERE id = OLD.id;
END`
)

// TaskStore 封装一条 SQLite 连接。连接可从任意 goroutine 使用；
// 本应用为单窗口桌面工具，UI 均在主线程调用。
type TaskStore struct {
	db   *sqlite.DB
	path string
}

// openStore 打开 path 处的数据库（不存在则创建），并确保 schema 就绪。
func openStore(ctx context.Context, path string) (*TaskStore, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	db, err := sqlite.Open(ctx, path, sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}
	// WAL：提高读写并发；OpenOptions 已含 busy_timeout 与 foreign_keys。
	if _, err := db.Query(ctx, "PRAGMA journal_mode = WAL"); err != nil {
		db.Close()
		return nil, fmt.Errorf("启用 WAL 失败: %w", err)
	}
	// 让 task_tags 的级联删除生效；应用层删除任务时也会显式清理。
	if _, err := db.Execute(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		db.Close()
		return nil, fmt.Errorf("启用外键失败: %w", err)
	}
	if err := migrate(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	// 旧客户端删任务时不会清理关联表，每次打开顺手回收孤儿关联。
	if _, err := db.Execute(ctx, "DELETE FROM task_tags WHERE task_id NOT IN (SELECT id FROM tasks)"); err != nil {
		db.Close()
		return nil, fmt.Errorf("清理标签关联失败: %w", err)
	}
	return &TaskStore{db: db, path: path}, nil
}

// migrate 把数据库结构升级到 schemaVersion。
//
// 版本记录在 PRAGMA user_version 中：每一步迁移与版本号在同一事务里提交，
// 中途失败会整体回滚，下次启动可安全重试。旧库（user_version 为 0）
// 先幂等重建 v1 的基础结构，再按需补齐 v2 的列，不会丢失既有数据。
func migrate(ctx context.Context, db *sqlite.DB) error {
	current, err := userVersion(ctx, db)
	if err != nil {
		return err
	}
	if current > schemaVersion {
		return fmt.Errorf("数据库结构版本 %d 高于当前应用支持的 %d，请升级应用", current, schemaVersion)
	}
	for version := current + 1; version <= schemaVersion; version++ {
		stmts, err := migrationStatements(ctx, db, version)
		if err != nil {
			return err
		}
		stmts = append(stmts, sqlite.Statement{
			SQL: fmt.Sprintf("PRAGMA user_version = %d", version),
		})
		if _, err := db.Transaction(ctx, stmts); err != nil {
			return fmt.Errorf("升级数据库结构到 v%d 失败: %w", version, err)
		}
	}
	return nil
}

// userVersion 读取 PRAGMA user_version。
func userVersion(ctx context.Context, db *sqlite.DB) (int, error) {
	rows, err := db.Query(ctx, "PRAGMA user_version")
	if err != nil {
		return 0, fmt.Errorf("读取数据库结构版本失败: %w", err)
	}
	if len(rows.Values) == 0 || len(rows.Values[0]) != 1 {
		return 0, fmt.Errorf("读取数据库结构版本失败: 返回为空")
	}
	return int(asInt64(rows.Values[0][0])), nil
}

// migrationStatements 返回升到 version 需要的语句。
func migrationStatements(ctx context.Context, db *sqlite.DB, version int) ([]sqlite.Statement, error) {
	switch version {
	case 1:
		return statements(
			sqlCreateTable,
			sqlCreateSettings,
			sqlIndexCompleted,
			sqlIndexCreatedAt,
			sqlTriggerUpdated,
		), nil
	case 2:
		// 逐列检查后再补，兼容“列已加但版本号未写入”的半完成状态。
		existing, err := tableColumns(ctx, db, "tasks")
		if err != nil {
			return nil, err
		}
		var stmts []sqlite.Statement
		if !existing["due_on"] {
			stmts = append(stmts, sqlite.Statement{SQL: `ALTER TABLE tasks ADD COLUMN due_on TEXT`})
		}
		if !existing["priority"] {
			stmts = append(stmts, sqlite.Statement{
				SQL: `ALTER TABLE tasks ADD COLUMN priority TEXT CHECK (priority IS NULL OR priority IN ('high', 'medium', 'low'))`,
			})
		}
		if !existing["notes"] {
			stmts = append(stmts, sqlite.Statement{SQL: `ALTER TABLE tasks ADD COLUMN notes TEXT`})
		}
		stmts = append(stmts, sqlite.Statement{SQL: sqlIndexDueOn})
		return stmts, nil
	case 3:
		// 新表只增不改；顺带清掉旧客户端删任务时留下的孤儿关联。
		return statements(
			sqlCreateTags,
			sqlCreateTaskTags,
			sqlIndexTaskTags,
			`DELETE FROM task_tags WHERE task_id NOT IN (SELECT id FROM tasks)`,
		), nil
	case 4:
		existing, err := tableColumns(ctx, db, "tasks")
		if err != nil {
			return nil, err
		}
		stmts := statements(sqlCreateLists)
		if !existing["list_id"] {
			stmts = append(stmts, sqlite.Statement{
				SQL: `ALTER TABLE tasks ADD COLUMN list_id INTEGER REFERENCES lists(id) ON DELETE SET NULL`,
			})
		}
		stmts = append(stmts, sqlite.Statement{SQL: sqlIndexTaskList})
		return stmts, nil
	case 5:
		existing, err := tableColumns(ctx, db, "tasks")
		if err != nil {
			return nil, err
		}
		var stmts []sqlite.Statement
		if !existing["parent_id"] {
			stmts = append(stmts, sqlite.Statement{
				SQL: `ALTER TABLE tasks ADD COLUMN parent_id INTEGER REFERENCES tasks(id) ON DELETE CASCADE`,
			})
		}
		stmts = append(stmts, sqlite.Statement{SQL: sqlIndexTaskParent})
		return stmts, nil
	default:
		return nil, fmt.Errorf("未知的数据库迁移版本: %d", version)
	}
}

// statements 把若干 SQL 文本包成事务语句。
func statements(sqls ...string) []sqlite.Statement {
	out := make([]sqlite.Statement, 0, len(sqls))
	for _, sql := range sqls {
		out = append(out, sqlite.Statement{SQL: sql})
	}
	return out
}

// tableColumns 返回表的列名集合。
func tableColumns(ctx context.Context, db *sqlite.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return nil, fmt.Errorf("读取表结构失败: %w", err)
	}
	cols := make(map[string]bool, len(rows.Values))
	for _, v := range rows.Values {
		// cid | name | type | notnull | dflt_value | pk
		if len(v) >= 2 {
			cols[asString(v[1])] = true
		}
	}
	return cols, nil
}

// defaultDBPath 返回默认数据库路径：环境变量 TODOLIST_DB 优先，
// 否则 %APPDATA%\SimpleTodolist\data\todolist.db（与 .NET 桌面版一致）。
func defaultDBPath() (string, error) {
	if p := os.Getenv("TODOLIST_DB"); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("无法定位用户配置目录: %w", err)
	}
	return filepath.Join(dir, "SimpleTodolist", "data", "todolist.db"), nil
}

// openDefaultStore 打开默认路径的数据库。
func openDefaultStore(ctx context.Context) (*TaskStore, error) {
	path, err := defaultDBPath()
	if err != nil {
		return nil, err
	}
	return openStore(ctx, path)
}

// Path 返回数据库文件路径。
func (s *TaskStore) Path() string { return s.path }

// Close 关闭连接。
func (s *TaskStore) Close() error { return s.db.Close() }

// validateTitle 校验任务标题：去除首尾空格后 1～100 个字符。
func validateTitle(title string) (string, error) {
	t := strings.TrimSpace(title)
	if t == "" {
		return "", errors.New("任务内容不能为空")
	}
	if utf8.RuneCountInString(t) > 100 {
		return "", errors.New("任务内容不能超过 100 个字符")
	}
	return t, nil
}

// validateDueOn 校验截止日期：空串或 YYYY-MM-DD。
func validateDueOn(due string) (string, error) {
	due = strings.TrimSpace(due)
	if due == "" {
		return "", nil
	}
	t, err := time.Parse("2006-01-02", due)
	if err != nil {
		return "", errors.New("截止日期格式应为 YYYY-MM-DD")
	}
	return t.Format("2006-01-02"), nil
}

// validatePriority 校验优先级：空串、high、medium 或 low。
func validatePriority(p string) (string, error) {
	p = strings.ToLower(strings.TrimSpace(p))
	switch p {
	case "", PriorityHigh, PriorityMedium, PriorityLow:
		return p, nil
	default:
		return "", errors.New("优先级无效")
	}
}

// validateNotes 校验备注：去首尾空格后不超过 2000 个字符。
func validateNotes(notes string) (string, error) {
	notes = strings.TrimSpace(notes)
	if utf8.RuneCountInString(notes) > 2000 {
		return "", errors.New("备注不能超过 2000 个字符")
	}
	return notes, nil
}

// validateTags 规范化标签：去空白与开头的 #，去重，最多 10 个、每个 20 字符。
func validateTags(tags []string) ([]string, error) {
	out := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, raw := range tags {
		tag := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "#"))
		if tag == "" {
			continue
		}
		if utf8.RuneCountInString(tag) > maxTagLen {
			return nil, fmt.Errorf("标签不能超过 %d 个字符", maxTagLen)
		}
		if seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
		if len(out) > maxTags {
			return nil, fmt.Errorf("每个任务最多 %d 个标签", maxTags)
		}
	}
	return out, nil
}

// validate 校验并规范化全部可写字段。
func (in TaskInput) validate() (TaskInput, error) {
	title, err := validateTitle(in.Title)
	if err != nil {
		return TaskInput{}, err
	}
	due, err := validateDueOn(in.DueOn)
	if err != nil {
		return TaskInput{}, err
	}
	priority, err := validatePriority(in.Priority)
	if err != nil {
		return TaskInput{}, err
	}
	notes, err := validateNotes(in.Notes)
	if err != nil {
		return TaskInput{}, err
	}
	tags, err := validateTags(in.Tags)
	if err != nil {
		return TaskInput{}, err
	}
	return TaskInput{
		Title: title, DueOn: due, Priority: priority, Notes: notes, Tags: tags, ListID: in.ListID, ParentID: in.ParentID,
	}, nil
}

// List 返回按筛选条件的任务，按创建时间倒序（与需求规格说明书 9.2 一致）。
func (s *TaskStore) List(ctx context.Context, filter Filter) ([]Task, error) {
	q := "SELECT " + columns + " FROM tasks"
	switch filter {
	case FilterActive:
		q += " WHERE completed = 0"
	case FilterCompleted:
		q += " WHERE completed = 1"
	case FilterAll, "":
		// 全部。
	default:
		// 非法值回退为 all。
	}
	q += " ORDER BY created_at DESC, id DESC"
	rows, err := s.db.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("查询任务失败: %w", err)
	}
	tasks := make([]Task, 0, len(rows.Values))
	for _, v := range rows.Values {
		t, err := taskFromRow(v)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	if err := s.attachTags(ctx, tasks); err != nil {
		return nil, err
	}
	if err := s.attachLists(ctx, tasks); err != nil {
		return nil, err
	}
	attachSubtaskCounts(tasks)
	return tasks, nil
}

// attachSubtaskCounts 汇总每个父任务的直接子任务总数与已完成数。
func attachSubtaskCounts(tasks []Task) {
	type counts struct{ total, done int }
	byParent := make(map[int64]*counts)
	for _, t := range tasks {
		if t.ParentID == 0 {
			continue
		}
		c := byParent[t.ParentID]
		if c == nil {
			c = &counts{}
			byParent[t.ParentID] = c
		}
		c.total++
		if t.Completed {
			c.done++
		}
	}
	for i := range tasks {
		if c := byParent[tasks[i].ID]; c != nil {
			tasks[i].SubtaskTotal = c.total
			tasks[i].SubtaskDone = c.done
		}
	}
}

// attachLists 为列表中的任务补上清单名。
func (s *TaskStore) attachLists(ctx context.Context, tasks []Task) error {
	need := false
	for _, t := range tasks {
		if t.ListID != 0 {
			need = true
			break
		}
	}
	if !need {
		return nil
	}
	lists, err := s.Lists(ctx)
	if err != nil {
		return err
	}
	byID := make(map[int64]string, len(lists))
	for _, l := range lists {
		byID[l.ID] = l.Name
	}
	for i := range tasks {
		if tasks[i].ListID != 0 {
			tasks[i].ListName = byID[tasks[i].ListID]
		}
	}
	return nil
}

// attachTags 为列表中的任务补上标签（按名称排序）。
func (s *TaskStore) attachTags(ctx context.Context, tasks []Task) error {
	if len(tasks) == 0 {
		return nil
	}
	rows, err := s.db.Query(ctx, `SELECT tt.task_id, t.name
		FROM task_tags tt JOIN tags t ON t.id = tt.tag_id
		ORDER BY t.name`)
	if err != nil {
		return fmt.Errorf("查询标签失败: %w", err)
	}
	at := make(map[int64]int, len(tasks))
	for i := range tasks {
		at[tasks[i].ID] = i
	}
	for _, v := range rows.Values {
		if len(v) != 2 {
			continue
		}
		if i, ok := at[asInt64(v[0])]; ok {
			tasks[i].Tags = append(tasks[i].Tags, asString(v[1]))
		}
	}
	return nil
}

// Tags 返回已使用的标签名（按名称排序），用于输入建议。
func (s *TaskStore) Tags(ctx context.Context) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT DISTINCT t.name
		FROM tags t JOIN task_tags tt ON tt.tag_id = t.id
		ORDER BY t.name`)
	if err != nil {
		return nil, fmt.Errorf("查询标签失败: %w", err)
	}
	out := make([]string, 0, len(rows.Values))
	for _, v := range rows.Values {
		if len(v) == 1 && asString(v[0]) != "" {
			out = append(out, asString(v[0]))
		}
	}
	return out, nil
}

// Lists 返回全部清单，按名称排序。
func (s *TaskStore) Lists(ctx context.Context) ([]TaskList, error) {
	rows, err := s.db.Query(ctx, "SELECT id, name FROM lists ORDER BY name")
	if err != nil {
		return nil, fmt.Errorf("查询清单失败: %w", err)
	}
	out := make([]TaskList, 0, len(rows.Values))
	for _, v := range rows.Values {
		if len(v) != 2 {
			continue
		}
		out = append(out, TaskList{ID: asInt64(v[0]), Name: asString(v[1])})
	}
	return out, nil
}

// validateListName 校验清单名：去空格后 1～20 字符，且不能占用保留名。
func validateListName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("清单名称不能为空")
	}
	if utf8.RuneCountInString(name) > maxTagLen {
		return "", fmt.Errorf("清单名称不能超过 %d 个字符", maxTagLen)
	}
	if name == ListInboxName || name == ListAllName {
		return "", fmt.Errorf("「%s」是保留名称", name)
	}
	return name, nil
}

// CreateList 新建清单并返回它。
func (s *TaskStore) CreateList(ctx context.Context, name string) (TaskList, error) {
	name, err := validateListName(name)
	if err != nil {
		return TaskList{}, err
	}
	if exists, err := s.listExists(ctx, name); err != nil {
		return TaskList{}, err
	} else if exists {
		return TaskList{}, fmt.Errorf("清单「%s」已存在", name)
	}
	res, err := s.db.Execute(ctx, "INSERT INTO lists (name) VALUES (?)", name)
	if err != nil {
		return TaskList{}, fmt.Errorf("新建清单失败: %w", err)
	}
	return TaskList{ID: res.LastInsertID, Name: name}, nil
}

// RenameList 重命名清单。
func (s *TaskStore) RenameList(ctx context.Context, id int64, name string) (TaskList, error) {
	name, err := validateListName(name)
	if err != nil {
		return TaskList{}, err
	}
	if exists, err := s.listExistsExcept(ctx, name, id); err != nil {
		return TaskList{}, err
	} else if exists {
		return TaskList{}, fmt.Errorf("清单「%s」已存在", name)
	}
	res, err := s.db.Execute(ctx, "UPDATE lists SET name = ? WHERE id = ?", name, id)
	if err != nil {
		return TaskList{}, fmt.Errorf("重命名清单失败: %w", err)
	}
	if res.Changes == 0 {
		return TaskList{}, ErrNotFound
	}
	return TaskList{ID: id, Name: name}, nil
}

// RemoveList 删除清单，其中的任务移回收件箱。
func (s *TaskStore) RemoveList(ctx context.Context, id int64) error {
	results, err := s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: "UPDATE tasks SET list_id = NULL WHERE list_id = ?", Args: []any{id}},
		{SQL: "DELETE FROM lists WHERE id = ?", Args: []any{id}},
	})
	if err != nil {
		return fmt.Errorf("删除清单失败: %w", err)
	}
	if len(results) != 2 || results[1].Changes == 0 {
		return ErrNotFound
	}
	return nil
}

// listExists 报告名称是否已被占用。
func (s *TaskStore) listExists(ctx context.Context, name string) (bool, error) {
	rows, err := s.db.Query(ctx, "SELECT 1 FROM lists WHERE name = ?", name)
	if err != nil {
		return false, fmt.Errorf("查询清单失败: %w", err)
	}
	return len(rows.Values) > 0, nil
}

// listExistsExcept 报告除 id 外是否已有同名清单。
func (s *TaskStore) listExistsExcept(ctx context.Context, name string, id int64) (bool, error) {
	rows, err := s.db.Query(ctx, "SELECT 1 FROM lists WHERE name = ? AND id <> ?", name, id)
	if err != nil {
		return false, fmt.Errorf("查询清单失败: %w", err)
	}
	return len(rows.Values) > 0, nil
}

// requireList 确认清单存在；0 表示收件箱，永远合法。
func (s *TaskStore) requireList(ctx context.Context, id int64) error {
	if id == 0 {
		return nil
	}
	rows, err := s.db.Query(ctx, "SELECT 1 FROM lists WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("查询清单失败: %w", err)
	}
	if len(rows.Values) == 0 {
		return errors.New("清单不存在")
	}
	return nil
}

// setTags 用 tags 替换任务的标签关联，标签本身不存在时创建。
func (s *TaskStore) setTags(ctx context.Context, id int64, tags []string) error {
	stmts := []sqlite.Statement{{SQL: "DELETE FROM task_tags WHERE task_id = ?", Args: []any{id}}}
	for _, tag := range tags {
		stmts = append(stmts,
			sqlite.Statement{SQL: "INSERT OR IGNORE INTO tags (name) VALUES (?)", Args: []any{tag}},
			sqlite.Statement{
				SQL:  "INSERT OR IGNORE INTO task_tags (task_id, tag_id) SELECT ?, id FROM tags WHERE name = ?",
				Args: []any{id, tag},
			},
		)
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("保存标签失败: %w", err)
	}
	return nil
}

// Add 新增一条未完成任务，返回新任务。
func (s *TaskStore) Add(ctx context.Context, title string) (Task, error) {
	return s.AddTask(ctx, TaskInput{Title: title})
}

// AddTask 新增一条任务（含可选的截止日期、优先级、备注与父任务）。
func (s *TaskStore) AddTask(ctx context.Context, in TaskInput) (Task, error) {
	in, err := in.validate()
	if err != nil {
		return Task{}, err
	}
	if err := s.requireList(ctx, in.ListID); err != nil {
		return Task{}, err
	}
	if in.ParentID < 0 {
		return Task{}, errors.New("父任务不存在")
	}
	if in.ParentID > 0 {
		if _, err := s.get(ctx, in.ParentID); err != nil {
			return Task{}, errors.New("父任务不存在")
		}
	}
	res, err := s.db.Execute(ctx, `INSERT INTO tasks (title, due_on, priority, notes, list_id, parent_id)
		VALUES (?, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, 0), NULLIF(?, 0))`,
		in.Title, in.DueOn, in.Priority, in.Notes, in.ListID, in.ParentID)
	if err != nil {
		return Task{}, fmt.Errorf("保存任务失败: %w", err)
	}
	if err := s.setTags(ctx, res.LastInsertID, in.Tags); err != nil {
		// 标签写入失败时回滚刚插入的任务，避免留下半条记录。
		_, _ = s.db.Execute(ctx, "DELETE FROM tasks WHERE id = ?", res.LastInsertID)
		return Task{}, err
	}
	return s.get(ctx, res.LastInsertID)
}

// UpdateTask 修改任务全部可写字段并返回最新任务；任务不存在返回 ErrNotFound。
func (s *TaskStore) UpdateTask(ctx context.Context, id int64, in TaskInput) (Task, error) {
	in, err := in.validate()
	if err != nil {
		return Task{}, err
	}
	if err := s.requireList(ctx, in.ListID); err != nil {
		return Task{}, err
	}
	res, err := s.db.Execute(ctx, `UPDATE tasks
		SET title = ?, due_on = NULLIF(?, ''), priority = NULLIF(?, ''), notes = NULLIF(?, ''),
			list_id = NULLIF(?, 0)
		WHERE id = ?`,
		in.Title, in.DueOn, in.Priority, in.Notes, in.ListID, id)
	if err != nil {
		return Task{}, fmt.Errorf("更新任务失败: %w", err)
	}
	if res.Changes == 0 {
		return Task{}, ErrNotFound
	}
	if err := s.setTags(ctx, id, in.Tags); err != nil {
		return Task{}, err
	}
	return s.get(ctx, id)
}

// Restore 把一条已删除的任务按原 ID 与时间戳重新插入，用于撤销删除。
func (s *TaskStore) Restore(ctx context.Context, t Task) (Task, error) {
	in, err := TaskInput{
		Title: t.Title, DueOn: t.DueOn, Priority: t.Priority, Notes: t.Notes, Tags: t.Tags,
	}.validate()
	if err != nil {
		return Task{}, err
	}
	// 撤销期间清单可能已被删除：回落到收件箱，而不是让恢复失败。
	listID := t.ListID
	if err := s.requireList(ctx, listID); err != nil {
		listID = 0
	}
	// 父任务可能尚未恢复（或已被删除）：找不到时作为顶层任务恢复。
	parentID := t.ParentID
	if parentID == t.ID {
		parentID = 0
	} else if parentID != 0 {
		if _, err := s.get(ctx, parentID); err != nil {
			parentID = 0
		}
	}
	completed := 0
	if t.Completed {
		completed = 1
	}
	_, err = s.db.Execute(ctx, `INSERT INTO tasks (id, title, completed, due_on, priority, notes, list_id, parent_id, created_at, updated_at)
		VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, 0), NULLIF(?, 0), ?, ?)`,
		t.ID, in.Title, completed, in.DueOn, in.Priority, in.Notes, listID, parentID, t.CreatedAt, t.UpdatedAt)
	if err != nil {
		return Task{}, fmt.Errorf("恢复任务失败: %w", err)
	}
	if err := s.setTags(ctx, t.ID, in.Tags); err != nil {
		_, _ = s.db.Execute(ctx, "DELETE FROM tasks WHERE id = ?", t.ID)
		return Task{}, err
	}
	return s.get(ctx, t.ID)
}

// UpdateTitle 修改任务标题并返回最新任务；任务不存在返回 ErrNotFound。
func (s *TaskStore) UpdateTitle(ctx context.Context, id int64, title string) (Task, error) {
	t, err := validateTitle(title)
	if err != nil {
		return Task{}, err
	}
	res, err := s.db.Execute(ctx, "UPDATE tasks SET title = ? WHERE id = ?", t, id)
	if err != nil {
		return Task{}, fmt.Errorf("更新任务失败: %w", err)
	}
	if res.Changes == 0 {
		return Task{}, ErrNotFound
	}
	return s.get(ctx, id)
}

// SetCompleted 设置任务完成状态并返回最新任务；任务不存在返回 ErrNotFound。
func (s *TaskStore) SetCompleted(ctx context.Context, id int64, completed bool) (Task, error) {
	v := 0
	if completed {
		v = 1
	}
	res, err := s.db.Execute(ctx, "UPDATE tasks SET completed = ? WHERE id = ?", v, id)
	if err != nil {
		return Task{}, fmt.Errorf("更新任务状态失败: %w", err)
	}
	if res.Changes == 0 {
		return Task{}, ErrNotFound
	}
	return s.get(ctx, id)
}

// SetParent 调整任务的父子关系：parentID 为 0 时提升为顶层任务，
// >0 时挂到目标父任务下（同时归入父任务的清单）。拒绝自引用与成环。
func (s *TaskStore) SetParent(ctx context.Context, id, parentID int64) (Task, error) {
	if _, err := s.get(ctx, id); err != nil {
		return Task{}, err
	}
	if parentID < 0 {
		return Task{}, errors.New("父任务不存在")
	}
	if parentID == id {
		return Task{}, errors.New("不能将任务设为自己的子任务")
	}
	listID := int64(0)
	if parentID > 0 {
		parent, err := s.get(ctx, parentID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return Task{}, errors.New("父任务不存在")
			}
			return Task{}, err
		}
		// 目标父任务不能是当前任务的任何后代。
		rows, err := s.db.Query(ctx, `WITH RECURSIVE sub(id) AS (
				SELECT id FROM tasks WHERE id = ?
				UNION
				SELECT tasks.id FROM tasks JOIN sub ON tasks.parent_id = sub.id
			)
			SELECT id FROM sub WHERE id = ?`, id, parentID)
		if err != nil {
			return Task{}, fmt.Errorf("查询子任务失败: %w", err)
		}
		if len(rows.Values) > 0 {
			return Task{}, errors.New("不能将任务移动到其子任务下")
		}
		listID = parent.ListID
	}
	var res sqlite.Result
	var err error
	if parentID > 0 {
		res, err = s.db.Execute(ctx,
			"UPDATE tasks SET parent_id = ?, list_id = NULLIF(?, 0) WHERE id = ?", parentID, listID, id)
	} else {
		res, err = s.db.Execute(ctx, "UPDATE tasks SET parent_id = NULL WHERE id = ?", id)
	}
	if err != nil {
		return Task{}, fmt.Errorf("调整任务层级失败: %w", err)
	}
	if res.Changes == 0 {
		return Task{}, ErrNotFound
	}
	return s.get(ctx, id)
}

// Remove 物理删除一条任务、它的全部子任务及其标签关联。
func (s *TaskStore) Remove(ctx context.Context, id int64) error {
	rows, err := s.db.Query(ctx, `WITH RECURSIVE sub(id) AS (
			SELECT id FROM tasks WHERE id = ?
			UNION ALL
			SELECT tasks.id FROM tasks JOIN sub ON tasks.parent_id = sub.id
		)
		SELECT id FROM sub`, id)
	if err != nil {
		return fmt.Errorf("查询子任务失败: %w", err)
	}
	if len(rows.Values) == 0 {
		return ErrNotFound
	}
	ids := make([]int64, 0, len(rows.Values))
	for _, v := range rows.Values {
		if len(v) >= 1 {
			ids = append(ids, asInt64(v[0]))
		}
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	results, err := s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: "DELETE FROM task_tags WHERE task_id IN (" + placeholders + ")", Args: args},
		{SQL: "DELETE FROM tasks WHERE id IN (" + placeholders + ")", Args: args},
	})
	if err != nil {
		return fmt.Errorf("删除任务失败: %w", err)
	}
	if len(results) != 2 || results[1].Changes == 0 {
		return ErrNotFound
	}
	return nil
}

// ClearCompleted 清除所有已完成任务，返回清除数量。
// 已完成父任务被清除时，它未完成的子任务会保留并提升为顶层任务。
func (s *TaskStore) ClearCompleted(ctx context.Context) (int, error) {
	results, err := s.db.Transaction(ctx, []sqlite.Statement{
		{SQL: "UPDATE tasks SET parent_id = NULL WHERE completed = 0 AND parent_id IN (SELECT id FROM tasks WHERE completed = 1)"},
		{SQL: "DELETE FROM task_tags WHERE task_id IN (SELECT id FROM tasks WHERE completed = 1)"},
		{SQL: "DELETE FROM tasks WHERE completed = 1"},
	})
	if err != nil {
		return 0, fmt.Errorf("清除已完成任务失败: %w", err)
	}
	if len(results) != 3 {
		return 0, fmt.Errorf("清除已完成任务失败: 结果异常")
	}
	return int(results[2].Changes), nil
}

// Stats 统计未完成与已完成数量。
func (s *TaskStore) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	rows, err := s.db.Query(ctx, "SELECT completed, COUNT(*) FROM tasks GROUP BY completed")
	if err != nil {
		return st, fmt.Errorf("统计任务失败: %w", err)
	}
	for _, v := range rows.Values {
		if len(v) != 2 {
			return st, fmt.Errorf("统计记录字段数异常: %d", len(v))
		}
		if asInt64(v[0]) == 1 {
			st.Completed = int(asInt64(v[1]))
		} else {
			st.Active = int(asInt64(v[1]))
		}
	}
	return st, nil
}

// Setting 返回键为 key 的设置值；不存在时返回空字符串。
func (s *TaskStore) Setting(ctx context.Context, key string) (string, error) {
	rows, err := s.db.Query(ctx, "SELECT value FROM settings WHERE key = ?", key)
	if err != nil {
		return "", fmt.Errorf("读取设置失败: %w", err)
	}
	if len(rows.Values) == 0 || len(rows.Values[0]) != 1 {
		return "", nil
	}
	return asString(rows.Values[0][0]), nil
}

// SetSetting 写入一条键值设置（存在则覆盖）。
func (s *TaskStore) SetSetting(ctx context.Context, key, value string) error {
	if _, err := s.db.Execute(ctx,
		"INSERT OR REPLACE INTO settings (key, value) VALUES (?, ?)", key, value); err != nil {
		return fmt.Errorf("保存设置失败: %w", err)
	}
	return nil
}

// Backup 先做 WAL checkpoint，再把数据库复制到 dest。
func (s *TaskStore) Backup(ctx context.Context, dest string) error {
	if _, err := s.db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return fmt.Errorf("数据库检查点失败: %w", err)
	}
	src, err := os.Open(s.path)
	if err != nil {
		return fmt.Errorf("打开数据库文件失败: %w", err)
	}
	defer src.Close()
	dst, err := os.Create(dest)
	if err != nil {
		return fmt.Errorf("创建备份文件失败: %w", err)
	}
	defer dst.Close()
	if _, err := io.Copy(dst, src); err != nil {
		return fmt.Errorf("复制数据库失败: %w", err)
	}
	return dst.Sync()
}

// backupPrefix 是自动备份文件名前缀，便于轮转时识别。
const backupPrefix = "todolist-"

// BackupDir 返回数据库旁的备份目录。
func (s *TaskStore) BackupDir() string {
	return filepath.Join(filepath.Dir(s.path), "backups")
}

// RotateBackup 在备份目录写一份带时间戳的快照，并只保留最近 keep 份。
// 返回快照路径。启动时调用即可完成“自动备份 + 轮转”。
func (s *TaskStore) RotateBackup(ctx context.Context, keep int) (string, error) {
	if keep < 1 {
		keep = 1
	}
	dir := s.BackupDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建备份目录失败: %w", err)
	}
	now := time.Now()
	name := backupPrefix + now.Format("20060102-150405.000") + ".db"
	dest := filepath.Join(dir, name)
	// 先写临时文件再改名，避免崩溃时留下被当作有效快照的半份文件。
	tmp := dest + ".tmp"
	if err := s.Backup(ctx, tmp); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, dest); err != nil {
		os.Remove(tmp)
		return "", fmt.Errorf("保存备份快照失败: %w", err)
	}
	if err := pruneBackups(dir, keep); err != nil {
		return dest, err
	}
	return dest, nil
}

// pruneBackups 删除超出 keep 份的旧快照（按文件名时间戳排序）。
func pruneBackups(dir string, keep int) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("读取备份目录失败: %w", err)
	}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasPrefix(n, backupPrefix) || !strings.HasSuffix(n, ".db") {
			continue
		}
		names = append(names, n)
	}
	if len(names) <= keep {
		return nil
	}
	sort.Strings(names)
	for _, n := range names[:len(names)-keep] {
		if err := os.Remove(filepath.Join(dir, n)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("清理旧备份失败: %w", err)
		}
	}
	return nil
}

// get 按 ID 取一条任务。
func (s *TaskStore) get(ctx context.Context, id int64) (Task, error) {
	rows, err := s.db.Query(ctx, "SELECT "+columns+" FROM tasks WHERE id = ?", id)
	if err != nil {
		return Task{}, fmt.Errorf("查询任务失败: %w", err)
	}
	if len(rows.Values) == 0 {
		return Task{}, ErrNotFound
	}
	t, err := taskFromRow(rows.Values[0])
	if err != nil {
		return Task{}, err
	}
	tags, err := s.db.Query(ctx, `SELECT t.name FROM task_tags tt JOIN tags t ON t.id = tt.tag_id
		WHERE tt.task_id = ? ORDER BY t.name`, id)
	if err != nil {
		return Task{}, fmt.Errorf("查询标签失败: %w", err)
	}
	for _, v := range tags.Values {
		if len(v) == 1 {
			t.Tags = append(t.Tags, asString(v[0]))
		}
	}
	if t.ListID != 0 {
		lists, err := s.db.Query(ctx, "SELECT name FROM lists WHERE id = ?", t.ListID)
		if err != nil {
			return Task{}, fmt.Errorf("查询清单失败: %w", err)
		}
		if len(lists.Values) > 0 && len(lists.Values[0]) == 1 {
			t.ListName = asString(lists.Values[0][0])
		}
	}
	subs, err := s.db.Query(ctx, "SELECT completed FROM tasks WHERE parent_id = ?", id)
	if err != nil {
		return Task{}, fmt.Errorf("查询子任务失败: %w", err)
	}
	for _, v := range subs.Values {
		if len(v) == 1 {
			t.SubtaskTotal++
			if asInt64(v[0]) == 1 {
				t.SubtaskDone++
			}
		}
	}
	return t, nil
}

// taskFromRow 把一行查询结果转成 Task。
func taskFromRow(v []any) (Task, error) {
	if len(v) != 10 {
		return Task{}, fmt.Errorf("任务记录字段数异常: %d", len(v))
	}
	return Task{
		ID:        asInt64(v[0]),
		Title:     asString(v[1]),
		Completed: asInt64(v[2]) == 1,
		DueOn:     asString(v[3]),
		Priority:  asString(v[4]),
		Notes:     asString(v[5]),
		ListID:    asInt64(v[6]),
		ParentID:  asInt64(v[7]),
		CreatedAt: asString(v[8]),
		UpdatedAt: asString(v[9]),
	}, nil
}

// asInt64 把 SQLite 单元格值转为 int64。
func asInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case float64:
		return int64(x)
	default:
		return 0
	}
}

// asString 把 SQLite 单元格值转为字符串（TEXT 或 BLOB 均可）。
func asString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	default:
		return ""
	}
}
