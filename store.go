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
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/sqlite"
)

// Task 是一条待办事项。
type Task struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Completed bool   `json:"completed"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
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
	columns = "id, title, completed, created_at, updated_at"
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
	sqlTriggerUpdated = `CREATE TRIGGER IF NOT EXISTS trg_tasks_updated_at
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
	for _, stmt := range []string{sqlCreateTable, sqlCreateSettings, sqlIndexCompleted, sqlIndexCreatedAt, sqlTriggerUpdated} {
		if _, err := db.Execute(ctx, stmt); err != nil {
			db.Close()
			return nil, fmt.Errorf("初始化数据库结构失败: %w", err)
		}
	}
	return &TaskStore{db: db, path: path}, nil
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
		if len(v) != 5 {
			return nil, fmt.Errorf("任务记录字段数异常: %d", len(v))
		}
		tasks = append(tasks, Task{
			ID:        asInt64(v[0]),
			Title:     asString(v[1]),
			Completed: asInt64(v[2]) == 1,
			CreatedAt: asString(v[3]),
			UpdatedAt: asString(v[4]),
		})
	}
	return tasks, nil
}

// Add 新增一条未完成任务，返回新任务。
func (s *TaskStore) Add(ctx context.Context, title string) (Task, error) {
	t, err := validateTitle(title)
	if err != nil {
		return Task{}, err
	}
	res, err := s.db.Execute(ctx, "INSERT INTO tasks (title) VALUES (?)", t)
	if err != nil {
		return Task{}, fmt.Errorf("保存任务失败: %w", err)
	}
	return s.get(ctx, res.LastInsertID)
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

// Remove 物理删除一条任务。
func (s *TaskStore) Remove(ctx context.Context, id int64) error {
	res, err := s.db.Execute(ctx, "DELETE FROM tasks WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("删除任务失败: %w", err)
	}
	if res.Changes == 0 {
		return ErrNotFound
	}
	return nil
}

// ClearCompleted 清除所有已完成任务，返回清除数量。
func (s *TaskStore) ClearCompleted(ctx context.Context) (int, error) {
	res, err := s.db.Execute(ctx, "DELETE FROM tasks WHERE completed = 1")
	if err != nil {
		return 0, fmt.Errorf("清除已完成任务失败: %w", err)
	}
	return int(res.Changes), nil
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

// get 按 ID 取一条任务。
func (s *TaskStore) get(ctx context.Context, id int64) (Task, error) {
	rows, err := s.db.Query(ctx, "SELECT "+columns+" FROM tasks WHERE id = ?", id)
	if err != nil {
		return Task{}, fmt.Errorf("查询任务失败: %w", err)
	}
	if len(rows.Values) == 0 {
		return Task{}, ErrNotFound
	}
	v := rows.Values[0]
	if len(v) != 5 {
		return Task{}, fmt.Errorf("任务记录字段数异常: %d", len(v))
	}
	return Task{
		ID:        asInt64(v[0]),
		Title:     asString(v[1]),
		Completed: asInt64(v[2]) == 1,
		CreatedAt: asString(v[3]),
		UpdatedAt: asString(v[4]),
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
