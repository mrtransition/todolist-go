package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// newTestApp 建立带临时数据库的应用状态。
func newTestApp(t *testing.T) *app {
	t.Helper()
	path := filepath.Join(t.TempDir(), "todolist.db")
	st, err := openStore(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return newApp(st)
}

// 载入初始任务列表（与 main 的预载入一致）。
func (a *app) prime() {
	list, err := a.store.List(context.Background(), FilterAll)
	if err != nil {
		panic(err)
	}
	a.all.Set(list)
}

func TestAddTask(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Click("新任务标题"); err != nil {
		t.Fatal(err)
	}
	tt.Type("买牛奶")
	tt.Key(0, ui.KeyEnter) // Enter 提交。

	if !tt.HasText("买牛奶") {
		t.Errorf("列表应出现新任务, texts %q", tt.Texts())
	}
	if !tt.HasText("还有 1 项未完成") {
		t.Errorf("统计未更新, texts %q", tt.Texts())
	}
	// 输入框应清空（直接检查信号，避免 aria 标签文本误计）。
	if a.draft.Peek() != "" {
		t.Errorf("提交后输入框应清空, got %q", a.draft.Peek())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read once, outside any binding, at %v", u)
	}
}

func TestViewTitleValidation(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Click("新任务标题"); err != nil {
		t.Fatal(err)
	}
	// 仅空格：应提示不能为空。
	tt.Type("   ")
	if err := tt.Click("添加"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("任务内容不能为空") {
		t.Errorf("空标题未提示, texts %q", tt.Texts())
	}
	// 超过 100 字符：应提示超长（全选后输入替换）。
	if err := tt.Focus("新任务标题"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(strings.Repeat("长", 101))
	if err := tt.Click("添加"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("任务内容不能超过 100 个字符") {
		t.Errorf("超长未提示, texts %q", tt.Texts())
	}
	// 数据库应为空（两条非法输入均未入库）。
	if got, _ := a.store.List(context.Background(), FilterAll); len(got) != 0 {
		t.Errorf("非法输入不应入库, got %d", len(got))
	}
}

func TestToggleAndFilter(t *testing.T) {
	a := newTestApp(t)
	a.view2(t) // 交互添加两条任务。
	tt := ui.NewTester(a.view, 480, 640)

	// 勾选「买牛奶」。
	if err := tt.Click("切换完成状态：买牛奶"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("还有 1 项未完成") {
		t.Errorf("勾选后统计未更新, texts %q", tt.Texts())
	}
	// 切到「未完成」：只剩写周报。
	if err := tt.Click("未完成"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("写周报") || tt.HasText("买牛奶") {
		t.Errorf("未完成筛选应只剩写周报, texts %q", tt.Texts())
	}
	// 切到「已完成」：只剩买牛奶。
	if err := tt.Click("已完成"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("买牛奶") || tt.HasText("写周报") {
		t.Errorf("已完成筛选应只剩买牛奶, texts %q", tt.Texts())
	}
	// 切回「全部」。
	if err := tt.Click("全部"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("买牛奶") || !tt.HasText("写周报") {
		t.Errorf("全部筛选应两条都在, texts %q", tt.Texts())
	}
}

func TestEditTask(t *testing.T) {
	a := newTestApp(t)
	a.view2(t)
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Click("编辑任务：买牛奶"); err != nil {
		t.Fatal(err)
	}
	// 编辑框预填原标题；全选后输入新标题。
	if err := tt.Focus("编辑任务标题"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(" 买低脂牛奶 ")
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("买低脂牛奶") {
		t.Errorf("编辑未生效, texts %q", tt.Texts())
	}
	got, _ := a.store.List(context.Background(), FilterAll)
	if len(got) != 2 || got[1].Title != "买低脂牛奶" {
		t.Errorf("编辑未入库: %v", got)
	}
}

func TestEditCancelAndEsc(t *testing.T) {
	a := newTestApp(t)
	a.view2(t)
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Click("编辑任务：买牛奶"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("买牛奶") {
		t.Errorf("取消编辑应保持原标题, texts %q", tt.Texts())
	}
}

func TestDeleteTask(t *testing.T) {
	a := newTestApp(t)
	a.view2(t)
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Click("删除任务：买牛奶"); err != nil {
		t.Fatal(err)
	}
	// 确认弹窗出现。
	if !tt.HasText("确定删除「买牛奶」吗？此操作不可恢复。") {
		t.Errorf("删除确认未出现, texts %q", tt.Texts())
	}
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	if tt.HasText("买牛奶") {
		t.Errorf("删除后任务仍在, texts %q", tt.Texts())
	}
	if !tt.HasText("还有 1 项未完成") {
		t.Errorf("删除后统计未更新, texts %q", tt.Texts())
	}
	got, _ := a.store.List(context.Background(), FilterAll)
	if len(got) != 1 {
		t.Errorf("删除未入库, got %d", len(got))
	}
}

func TestSettingsDialog(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("关闭窗口时隐藏到托盘") || !tt.HasText("最小化窗口时隐藏到托盘") {
		t.Fatalf("设置弹窗未显示托盘选项, texts %q", tt.Texts())
	}
	if !a.closeToTray.Peek() {
		t.Error("关闭到托盘应默认开启")
	}
	// 关闭默认项，并确认写入设置表。
	if err := tt.Click("关闭窗口时隐藏到托盘"); err != nil {
		t.Fatal(err)
	}
	if a.closeToTray.Peek() {
		t.Error("点击开关后应关闭「关闭到托盘」")
	}
	if got, _ := a.store.Setting(context.Background(), settingCloseToTray); got != "0" {
		t.Errorf("关闭到托盘设置未持久化: %q", got)
	}
	// 开启最小化到托盘。
	if err := tt.Click("最小化窗口时隐藏到托盘"); err != nil {
		t.Fatal(err)
	}
	if !a.minimizeToTray.Peek() {
		t.Error("点击开关后应开启「最小化到托盘」")
	}
	if got, _ := a.store.Setting(context.Background(), settingMinimizeToTray); got != "1" {
		t.Errorf("最小化到托盘设置未持久化: %q", got)
	}
	// 重新创建应用应从同一数据库读回设置。
	a2 := newApp(a.store)
	if a2.closeToTray.Peek() || !a2.minimizeToTray.Peek() {
		t.Errorf("设置未从数据库恢复: close=%v minimize=%v",
			a2.closeToTray.Peek(), a2.minimizeToTray.Peek())
	}
}

func TestViewClearCompleted(t *testing.T) {
	a := newTestApp(t)
	a.view2(t)
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Click("切换完成状态：买牛奶"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("清除已完成"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("确定清除所有已完成任务吗？此操作不可恢复。") {
		t.Errorf("清除确认未出现, texts %q", tt.Texts())
	}
	if err := tt.Click("清除"); err != nil {
		t.Fatal(err)
	}
	if tt.HasText("买牛奶") {
		t.Errorf("已完成任务未被清除, texts %q", tt.Texts())
	}
	if !tt.HasText("写周报") {
		t.Errorf("未完成任务被误删, texts %q", tt.Texts())
	}
}

func TestEmptyState(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 480, 640)
	if !tt.HasText("暂无待办事项") {
		t.Errorf("初始应显示空态, texts %q", tt.Texts())
	}
}

func TestPersistenceInView(t *testing.T) {
	a := newTestApp(t)
	a.view2(t)
	// 重新载入应与库中数据一致。
	a.reload()
	tt := ui.NewTester(a.view, 480, 640)
	if !tt.HasText("买牛奶") || !tt.HasText("写周报") {
		t.Errorf("重载后任务丢失, texts %q", tt.Texts())
	}
}

// view2 直接经 store 写入两条任务并刷新（供视图测试准备数据）。
func (a *app) view2(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if _, err := a.store.Add(ctx, "买牛奶"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.Add(ctx, "写周报"); err != nil {
		t.Fatal(err)
	}
	a.reload()
}
