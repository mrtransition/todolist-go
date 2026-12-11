package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
