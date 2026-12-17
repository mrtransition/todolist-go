package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
)

// newTestStore 在临时目录建一个测试库。
func newTestStore(t *testing.T) *TaskStore {
	t.Helper()
	path := filepath.Join(t.TempDir(), "todolist.db")
	st, err := openStore(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestSchemaInit(t *testing.T) {
	st := newTestStore(t)
	// 表、索引、触发器均应可重复创建（幂等）。
	ctx := context.Background()
	if _, err := st.db.Query(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='tasks'"); err != nil {
		t.Fatal(err)
	}
}

func TestSettings(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	if v, err := st.Setting(ctx, "missing"); err != nil || v != "" {
		t.Fatalf("不存在的设置 = %q, %v；want 空值", v, err)
	}
	if err := st.SetSetting(ctx, "close_to_tray", "1"); err != nil {
		t.Fatal(err)
	}
	if v, err := st.Setting(ctx, "close_to_tray"); err != nil || v != "1" {
		t.Fatalf("设置读取 = %q, %v；want 1", v, err)
	}
	// 覆盖写入。
	if err := st.SetSetting(ctx, "close_to_tray", "0"); err != nil {
		t.Fatal(err)
	}
	if v, _ := st.Setting(ctx, "close_to_tray"); v != "0" {
		t.Fatalf("覆盖写入后 = %q；want 0", v)
	}
}

func TestAddAndList(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	a, err := st.Add(ctx, "  买牛奶  ")
	if err != nil {
		t.Fatal(err)
	}
	if a.Title != "买牛奶" {
		t.Errorf("标题未去首尾空格: %q", a.Title)
	}
	if a.Completed {
		t.Error("新任务应默认未完成")
	}
	if a.CreatedAt == "" || a.UpdatedAt == "" {
		t.Error("应记录创建与更新时间")
	}
	if _, err := st.Add(ctx, "测试第二条"); err != nil {
		t.Fatal(err)
	}

	got, err := st.List(ctx, FilterAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("全部任务数 = %d, want 2", len(got))
	}
	// 创建时间倒序：后添加的在前。
	if got[0].Title != "测试第二条" {
		t.Errorf("排序错误: 首条为 %q", got[0].Title)
	}
}

func TestTitleValidation(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	for _, bad := range []string{"", "   ", "\t\n"} {
		if _, err := st.Add(ctx, bad); err == nil || err.Error() != "任务内容不能为空" {
			t.Errorf("Add(%q) 错误 = %v, want 任务内容不能为空", bad, err)
		}
	}
	long := strings.Repeat("长", 101)
	if _, err := st.Add(ctx, long); err == nil || err.Error() != "任务内容不能超过 100 个字符" {
		t.Errorf("超长标题未被拦截")
	}
	// 恰好 100 字符应通过（与 Web 版 Array.from 语义一致：按字符计数）。
	if _, err := st.Add(ctx, strings.Repeat("字", 100)); err != nil {
		t.Errorf("100 字符标题应通过: %v", err)
	}
	// 编辑同样校验。
	if _, err := st.UpdateTitle(ctx, 1, "   "); err == nil || err.Error() != "任务内容不能为空" {
		t.Errorf("UpdateTitle 空标题未拦截")
	}
}

func TestCompleteToggle(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	task, err := st.Add(ctx, "买牛奶")
	if err != nil {
		t.Fatal(err)
	}
	updated, err := st.SetCompleted(ctx, task.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if !updated.Completed {
		t.Error("勾选后应为已完成")
	}
	// 触发器应把 updated_at 推后。
	time.Sleep(5 * time.Millisecond)
	updated, err = st.SetCompleted(ctx, task.ID, true) // 相同值也触发 UPDATE。
	if err != nil {
		t.Fatal(err)
	}
	if updated.UpdatedAt == updated.CreatedAt {
		t.Error("updated_at 应由触发器维护")
	}
	// 已完成可取消。
	updated, err = st.SetCompleted(ctx, task.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Completed {
		t.Error("取消勾选后应为未完成")
	}
}

func TestUpdateTitle(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	task, err := st.Add(ctx, "买牛奶")
	if err != nil {
		t.Fatal(err)
	}
	updated, err := st.UpdateTitle(ctx, task.ID, " 买低脂牛奶 ")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Title != "买低脂牛奶" {
		t.Errorf("编辑后标题 = %q", updated.Title)
	}
	if _, err := st.UpdateTitle(ctx, 999, "不存在"); !errors.Is(err, ErrNotFound) {
		t.Errorf("编辑不存在任务错误 = %v, want ErrNotFound", err)
	}
}

func TestRemove(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	task, err := st.Add(ctx, "待删任务")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Remove(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := st.List(ctx, FilterAll)
	if len(got) != 0 {
		t.Errorf("删除后仍有 %d 条", len(got))
	}
	if err := st.Remove(ctx, task.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("重复删除错误 = %v, want ErrNotFound", err)
	}
}

func TestFilterList(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	milk, _ := st.Add(ctx, "买牛奶")
	st.Add(ctx, "写周报")
	st.SetCompleted(ctx, milk.ID, true)

	all, _ := st.List(ctx, FilterAll)
	active, _ := st.List(ctx, FilterActive)
	completed, _ := st.List(ctx, FilterCompleted)
	if len(all) != 2 || len(active) != 1 || len(completed) != 1 {
		t.Errorf("筛选数量 all=%d active=%d completed=%d, want 2/1/1", len(all), len(active), len(completed))
	}
	if active[0].Title != "写周报" {
		t.Errorf("未完成筛选内容错误: %q", active[0].Title)
	}
	// 非法筛选回退为全部。
	fallback, _ := st.List(ctx, Filter("bogus"))
	if len(fallback) != 2 {
		t.Errorf("非法筛选应回退为全部, got %d", len(fallback))
	}
}

func TestClearCompleted(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	milk, _ := st.Add(ctx, "买牛奶")
	st.SetCompleted(ctx, milk.ID, true)
	st.Add(ctx, "写周报")

	n, err := st.ClearCompleted(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("清除数量 = %d, want 1", n)
	}
	got, _ := st.List(ctx, FilterAll)
	if len(got) != 1 || got[0].Title != "写周报" {
		t.Errorf("未完成任务被误删: %v", got)
	}
	// 再清除应返回 0。
	if n, _ := st.ClearCompleted(ctx); n != 0 {
		t.Errorf("空清除数量 = %d, want 0", n)
	}
}

func TestStats(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	milk, _ := st.Add(ctx, "买牛奶")
	st.Add(ctx, "写周报")
	st.Add(ctx, "第三条")
	st.SetCompleted(ctx, milk.ID, true)

	st2, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st2.Active != 2 || st2.Completed != 1 {
		t.Errorf("统计 = %+v, want active=2 completed=1", st2)
	}
}

func TestPersistenceAndCompatibility(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "todolist.db")

	// 第一遍：写入并关闭。
	st, err := openStore(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Add(context.Background(), "持久化任务"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// 第二遍：重新打开，数据仍在（含 schema 幂等重建）。
	st2, err := openStore(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	got, err := st2.List(context.Background(), FilterAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Title != "持久化任务" {
		t.Fatalf("重开后数据丢失: %v", got)
	}
}

func TestBackup(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	st.Add(ctx, "备份任务")
	dest := filepath.Join(t.TempDir(), "backup.db")
	if err := st.Backup(ctx, dest); err != nil {
		t.Fatal(err)
	}
	// 备份文件应可作为独立数据库打开并读出数据。
	restored, err := openStore(context.Background(), dest)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	got, _ := restored.List(ctx, FilterAll)
	if len(got) != 1 || got[0].Title != "备份任务" {
		t.Errorf("备份数据不完整: %v", got)
	}
}

func TestMigrateLegacySchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")

	// 模拟旧客户端建的库：没有 v2 的三列，user_version 为 0。
	db, err := sqlite.Open(ctx, path, sqlite.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT NOT NULL,
			completed INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`INSERT INTO tasks (title, created_at, updated_at)
			VALUES ('旧任务', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
	} {
		if _, err := db.Execute(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := openStore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if v, err := userVersion(ctx, st.db); err != nil || v != schemaVersion {
		t.Fatalf("升级后版本 = %d, %v；want %d", v, err, schemaVersion)
	}
	got, err := st.List(ctx, FilterAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Title != "旧任务" || got[0].DueOn != "" {
		t.Fatalf("旧数据升级后异常: %+v", got)
	}
	// 新列可写，旧数据不受影响。
	if _, err := st.UpdateTask(ctx, got[0].ID, TaskInput{
		Title: "旧任务", DueOn: "2026-02-01", Priority: PriorityLow, Notes: "补录",
	}); err != nil {
		t.Fatal(err)
	}
	got, _ = st.List(ctx, FilterAll)
	if got[0].DueOn != "2026-02-01" || got[0].Priority != PriorityLow || got[0].Notes != "补录" {
		t.Errorf("升级后新列不可用: %+v", got[0])
	}

	// 再次打开应幂等，不重复加列。
	st2, err := openStore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	cols, err := tableColumns(ctx, st2.db, "tasks")
	if err != nil {
		t.Fatal(err)
	}
	if !cols["due_on"] || !cols["priority"] || !cols["notes"] || !cols["list_id"] {
		t.Errorf("新列缺失: %v", cols)
	}
	// v3 的关联表也应就绪。
	for _, table := range []string{"tags", "task_tags", "lists"} {
		rows, err := st2.db.Query(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name=?", table)
		if err != nil || len(rows.Values) != 1 {
			t.Errorf("缺少表 %s: %v", table, err)
		}
	}
}

func TestTaskFieldsValidation(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	task, err := st.AddTask(ctx, TaskInput{
		Title:    "带字段任务",
		DueOn:    " 2026-02-01 ",
		Priority: "HIGH",
		Notes:    "  一段备注  ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if task.DueOn != "2026-02-01" || task.Priority != PriorityHigh || task.Notes != "一段备注" {
		t.Errorf("字段未规范化: %+v", task)
	}

	bad := []TaskInput{
		{Title: "x", DueOn: "2026/02/01"},
		{Title: "x", DueOn: "2026-02-30"},
		{Title: "x", Priority: "urgent"},
		{Title: "x", Notes: strings.Repeat("备", 2001)},
	}
	for _, in := range bad {
		if _, err := st.AddTask(ctx, in); err == nil {
			t.Errorf("非法输入未被拦截: %+v", in)
		}
	}
	// 空值应合法并落库为空串。
	empty, err := st.AddTask(ctx, TaskInput{Title: "无字段"})
	if err != nil {
		t.Fatal(err)
	}
	if empty.DueOn != "" || empty.Priority != "" || empty.Notes != "" {
		t.Errorf("空字段 = %+v", empty)
	}
}

func TestRestoreDeletedTask(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	task, err := st.AddTask(ctx, TaskInput{
		Title: "可恢复", DueOn: "2026-03-01", Priority: PriorityMedium, Notes: "备注",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetCompleted(ctx, task.ID, true); err != nil {
		t.Fatal(err)
	}
	complete, _ := st.get(ctx, task.ID)
	if err := st.Remove(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	restored, err := st.Restore(ctx, complete)
	if err != nil {
		t.Fatal(err)
	}
	if restored.ID != complete.ID || restored.CreatedAt != complete.CreatedAt ||
		!restored.Completed || restored.DueOn != "2026-03-01" ||
		restored.Priority != PriorityMedium || restored.Notes != "备注" {
		t.Errorf("恢复结果不一致: %+v vs %+v", restored, complete)
	}
	// 同一 ID 再次恢复应失败（主键冲突）。
	if _, err := st.Restore(ctx, complete); err == nil {
		t.Error("重复恢复应失败")
	}
}

func TestRotateBackup(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if _, err := st.Add(ctx, "备份任务"); err != nil {
		t.Fatal(err)
	}
	var latest string
	for i := 0; i < 3; i++ {
		path, err := st.RotateBackup(ctx, 2)
		if err != nil {
			t.Fatal(err)
		}
		latest = path
		time.Sleep(5 * time.Millisecond) // 文件名精确到毫秒。
	}
	entries, err := os.ReadDir(st.BackupDir())
	if err != nil {
		t.Fatal(err)
	}
	var snapshots int
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), backupPrefix) && strings.HasSuffix(e.Name(), ".db") {
			snapshots++
		}
	}
	if snapshots != 2 {
		t.Errorf("轮转后快照数 = %d, want 2", snapshots)
	}
	// 最新快照应可独立打开并读到数据。
	restored, err := openStore(ctx, latest)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	got, _ := restored.List(ctx, FilterAll)
	if len(got) != 1 || got[0].Title != "备份任务" {
		t.Errorf("快照内容不完整: %v", got)
	}
}

func TestLists(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	work, err := st.CreateList(ctx, "工作")
	if err != nil {
		t.Fatal(err)
	}
	home, err := st.CreateList(ctx, " 家务 ")
	if err != nil {
		t.Fatal(err)
	}
	if home.Name != "家务" {
		t.Errorf("清单名未去空格: %q", home.Name)
	}
	if _, err := st.CreateList(ctx, "工作"); err == nil {
		t.Error("重名清单应被拒绝")
	}
	if _, err := st.CreateList(ctx, ListInboxName); err == nil {
		t.Error("保留名应被拒绝")
	}
	if _, err := st.CreateList(ctx, strings.Repeat("长", 21)); err == nil {
		t.Error("超长清单名应被拒绝")
	}
	lists, err := st.Lists(ctx)
	if err != nil || len(lists) != 2 {
		t.Fatalf("清单 = %+v, %v", lists, err)
	}

	// 任务归属清单，列表带出清单名；收件箱 list_id 为 0。
	a, err := st.AddTask(ctx, TaskInput{Title: "写周报", ListID: work.ID})
	if err != nil {
		t.Fatal(err)
	}
	if a.ListID != work.ID || a.ListName != "工作" {
		t.Errorf("任务清单 = %d/%q", a.ListID, a.ListName)
	}
	b, err := st.AddTask(ctx, TaskInput{Title: "买牛奶"})
	if err != nil || b.ListID != 0 || b.ListName != "" {
		t.Errorf("默认应在收件箱: %+v, %v", b, err)
	}
	if _, err := st.AddTask(ctx, TaskInput{Title: "幽灵", ListID: 9999}); err == nil {
		t.Error("不存在的清单应被拒绝")
	}

	// 更新任务清单。
	updated, err := st.UpdateTask(ctx, b.ID, TaskInput{Title: "买牛奶", ListID: home.ID})
	if err != nil || updated.ListID != home.ID {
		t.Errorf("更新清单失败: %+v, %v", updated, err)
	}

	// 重命名影响任务列表显示。
	if _, err := st.RenameList(ctx, home.ID, "生活"); err != nil {
		t.Fatal(err)
	}
	list, _ := st.List(ctx, FilterAll)
	for _, task := range list {
		if task.ID == b.ID && task.ListName != "生活" {
			t.Errorf("改名后任务清单名 = %q", task.ListName)
		}
	}

	// 删除清单：任务移回收件箱，清单消失。
	if err := st.RemoveList(ctx, home.ID); err != nil {
		t.Fatal(err)
	}
	got, err := st.get(ctx, b.ID)
	if err != nil || got.ListID != 0 {
		t.Errorf("删除清单后应回收件箱: %+v, %v", got, err)
	}
	if lists, _ := st.Lists(ctx); len(lists) != 1 || lists[0].ID != work.ID {
		t.Errorf("剩余清单 = %+v", lists)
	}
}

func TestRestoreMissingListFallsBackToInbox(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	list, err := st.CreateList(ctx, "临时")
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.AddTask(ctx, TaskInput{Title: "随清单消失", ListID: list.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Remove(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.RemoveList(ctx, list.ID); err != nil {
		t.Fatal(err)
	}
	restored, err := st.Restore(ctx, task)
	if err != nil {
		t.Fatal(err)
	}
	if restored.ListID != 0 {
		t.Errorf("清单已删除时应回收件箱, got %d", restored.ListID)
	}
}

func TestTaskTags(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	task, err := st.AddTask(ctx, TaskInput{
		Title: "带标签任务",
		Tags:  []string{"工作", " 紧急 ", "#工作", "", "紧急"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 去空白、去 #、去重，并按名称排序返回。
	if len(task.Tags) != 2 || task.Tags[0] != "工作" || task.Tags[1] != "紧急" {
		t.Errorf("新增标签 = %v, want [工作 紧急]", task.Tags)
	}
	list, _ := st.List(ctx, FilterAll)
	if len(list) != 1 || !slicesEqual(list[0].Tags, task.Tags) {
		t.Errorf("列表标签 = %v", list[0].Tags)
	}
	all, err := st.Tags(ctx)
	if err != nil || !slicesEqual(all, []string{"工作", "紧急"}) {
		t.Errorf("标签建议 = %v, %v", all, err)
	}

	// 更新替换标签，旧关联被清理。
	updated, err := st.UpdateTask(ctx, task.ID, TaskInput{Title: "带标签任务", Tags: []string{"生活"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slicesEqual(updated.Tags, []string{"生活"}) {
		t.Errorf("更新后标签 = %v", updated.Tags)
	}
	if n := tagLinks(t, st, task.ID); n != 1 {
		t.Errorf("更新后关联数 = %d, want 1", n)
	}

	// 删除任务时清理关联。
	if err := st.Remove(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	if n := tagLinks(t, st, task.ID); n != 0 {
		t.Errorf("删除后仍有关联 %d 条", n)
	}
}

func TestRestoreTags(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	task, err := st.AddTask(ctx, TaskInput{Title: "恢复标签", Tags: []string{"工作", "本周"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Remove(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	restored, err := st.Restore(ctx, task)
	if err != nil {
		t.Fatal(err)
	}
	if !slicesEqual(restored.Tags, []string{"工作", "本周"}) {
		t.Errorf("恢复后标签 = %v", restored.Tags)
	}
}

func TestClearCompletedClearsTags(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	task, _ := st.AddTask(ctx, TaskInput{Title: "完成带标签", Tags: []string{"工作"}})
	if _, err := st.SetCompleted(ctx, task.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClearCompleted(ctx); err != nil {
		t.Fatal(err)
	}
	if n := tagLinks(t, st, task.ID); n != 0 {
		t.Errorf("清除后仍有关联 %d 条", n)
	}
}

func TestTagValidation(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	tooMany := make([]string, 11)
	for i := range tooMany {
		tooMany[i] = string(rune('a' + i))
	}
	if _, err := st.AddTask(ctx, TaskInput{Title: "x", Tags: tooMany}); err == nil {
		t.Error("超过 10 个标签未被拦截")
	}
	if _, err := st.AddTask(ctx, TaskInput{Title: "x", Tags: []string{strings.Repeat("长", 21)}}); err == nil {
		t.Error("超长标签未被拦截")
	}
	// 空标签直接忽略。
	ok, err := st.AddTask(ctx, TaskInput{Title: "x", Tags: []string{"", "  "}})
	if err != nil || len(ok.Tags) != 0 {
		t.Errorf("空标签应忽略: %v, %v", ok.Tags, err)
	}
}

// tagLinks 返回任务关联的标签数。
func tagLinks(t *testing.T, st *TaskStore, id int64) int {
	t.Helper()
	rows, err := st.db.Query(context.Background(), "SELECT COUNT(*) FROM task_tags WHERE task_id = ?", id)
	if err != nil || len(rows.Values) == 0 {
		t.Fatalf("统计关联失败: %v", err)
	}
	return int(asInt64(rows.Values[0][0]))
}

// slicesEqual 比较字符串切片。
func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestXSSAndSQLSafe(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	evil := `<script>alert("x")</script> ` + strings.Repeat("'", 3) + `" --;DROP TABLE tasks;`
	task, err := st.Add(ctx, evil)
	if err != nil {
		t.Fatal(err)
	}
	if task.Title != strings.TrimSpace(evil) {
		t.Errorf("特殊字符标题应按原文保存: %q", task.Title)
	}
	got, _ := st.List(ctx, FilterAll)
	if len(got) != 1 {
		t.Errorf("表未被破坏应有 1 条, got %d", len(got))
	}
}

func TestSubtasksStore(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	parent, err := st.AddTask(ctx, TaskInput{Title: "主任务"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.AddTask(ctx, TaskInput{Title: "子任务", ParentID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	if child.ParentID != parent.ID {
		t.Fatalf("子任务父 ID = %d, want %d", child.ParentID, parent.ID)
	}
	if _, err := st.AddTask(ctx, TaskInput{Title: "孤儿", ParentID: 9999}); err == nil {
		t.Error("不存在的父任务应被拒绝")
	}
	list, _ := st.List(ctx, FilterAll)
	for _, task := range list {
		if task.ID == parent.ID && (task.SubtaskTotal != 1 || task.SubtaskDone != 0) {
			t.Errorf("父任务子任务计数 = %d/%d, want 0/1", task.SubtaskDone, task.SubtaskTotal)
		}
	}
	if _, err := st.SetCompleted(ctx, child.ID, true); err != nil {
		t.Fatal(err)
	}
	list, _ = st.List(ctx, FilterAll)
	for _, task := range list {
		if task.ID == parent.ID && (task.SubtaskTotal != 1 || task.SubtaskDone != 1) {
			t.Errorf("父任务子任务计数 = %d/%d, want 1/1", task.SubtaskDone, task.SubtaskTotal)
		}
	}

	// 删除父任务级联子任务。
	if err := st.Remove(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.List(ctx, FilterAll); len(got) != 0 {
		t.Errorf("级联删除后应无任务, got %d", len(got))
	}

	// 清除已完成父任务时，未完成子任务保留为顶层任务。
	p2, _ := st.AddTask(ctx, TaskInput{Title: "已完成父任务"})
	c2, _ := st.AddTask(ctx, TaskInput{Title: "未完成子任务", ParentID: p2.ID})
	if _, err := st.SetCompleted(ctx, p2.ID, true); err != nil {
		t.Fatal(err)
	}
	if n, err := st.ClearCompleted(ctx); err != nil || n != 1 {
		t.Fatalf("ClearCompleted = %d, %v; want 1", n, err)
	}
	kept, err := st.get(ctx, c2.ID)
	if err != nil || kept.ParentID != 0 {
		t.Errorf("未完成子任务应提升为顶层: %+v, %v", kept, err)
	}
}

func TestSetParentStore(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	work, err := st.CreateList(ctx, "工作")
	if err != nil {
		t.Fatal(err)
	}
	parent, err := st.AddTask(ctx, TaskInput{Title: "主任务", ListID: work.ID})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.AddTask(ctx, TaskInput{Title: "待移动任务"})
	if err != nil {
		t.Fatal(err)
	}
	moved, err := st.SetParent(ctx, child.ID, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if moved.ParentID != parent.ID || moved.ListID != work.ID {
		t.Fatalf("移动后父 ID=%d 清单=%d, want %d/%d", moved.ParentID, moved.ListID, parent.ID, work.ID)
	}
	grand, err := st.AddTask(ctx, TaskInput{Title: "孙任务", ParentID: child.ID, ListID: work.ID})
	if err != nil {
		t.Fatal(err)
	}
	// 不能挂到自己的后代下，也不能成为自己的子任务。
	if _, err := st.SetParent(ctx, parent.ID, grand.ID); err == nil {
		t.Error("移动到孙任务下应被拒绝")
	}
	if _, err := st.SetParent(ctx, parent.ID, child.ID); err == nil {
		t.Error("移动到子任务下应被拒绝")
	}
	if _, err := st.SetParent(ctx, parent.ID, parent.ID); err == nil {
		t.Error("设为自己的子任务应被拒绝")
	}
	if _, err := st.SetParent(ctx, child.ID, 9999); err == nil {
		t.Error("不存在的父任务应被拒绝")
	}
	if _, err := st.SetParent(ctx, 9999, parent.ID); err == nil {
		t.Error("不存在的任务应被拒绝")
	}
	still, err := st.get(ctx, parent.ID)
	if err != nil || still.ParentID != 0 {
		t.Errorf("被拒绝的移动不应改变任务: %+v, %v", still, err)
	}
	// 提升为顶层任务后保留当前清单，孙任务仍挂在原任务下。
	promoted, err := st.SetParent(ctx, child.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if promoted.ParentID != 0 || promoted.ListID != work.ID {
		t.Errorf("提升后父 ID=%d 清单=%d, want 0/%d", promoted.ParentID, promoted.ListID, work.ID)
	}
	g, err := st.get(ctx, grand.ID)
	if err != nil || g.ParentID != child.ID {
		t.Errorf("孙任务应继续挂在原父任务下: %+v, %v", g, err)
	}
}
