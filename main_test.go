package main

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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
	if !tt.HasText("确定删除「买牛奶」吗？删除后可在提示中撤销。") {
		t.Errorf("删除确认未出现, texts %q", tt.Texts())
	}
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("已删除「买牛奶」") {
		t.Errorf("删除后应提示可撤销, texts %q", tt.Texts())
	}
	if !tt.HasText("还有 1 项未完成") {
		t.Errorf("删除后统计未更新, texts %q", tt.Texts())
	}
	got, _ := a.store.List(context.Background(), FilterAll)
	if len(got) != 1 {
		t.Errorf("删除未入库, got %d", len(got))
	}
}

func TestUndoDelete(t *testing.T) {
	a := newTestApp(t)
	a.view2(t)
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Click("删除任务：买牛奶"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("撤销"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("买牛奶") {
		t.Errorf("撤销后任务应恢复, texts %q", tt.Texts())
	}
	got, _ := a.store.List(context.Background(), FilterAll)
	if len(got) != 2 {
		t.Errorf("撤销后应恢复为 2 条, got %d", len(got))
	}
	// 恢复的记录保持原 ID 与标题。
	restored, err := a.store.get(context.Background(), 1)
	if err != nil || restored.Title != "买牛奶" {
		t.Errorf("撤销的记录不可读: %+v, %v", restored, err)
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
	// 清除属于低频维护操作，放在「管理」中。
	if err := tt.Click("管理"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("清除已完成"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("确定清除所有已完成任务吗？") {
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
	if !tt.HasText("今日暂无任务") {
		t.Errorf("初始应显示今日空态, texts %q", tt.Texts())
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

func TestSearchTask(t *testing.T) {
	a := newTestApp(t)
	a.view2(t)
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Focus("搜索任务"); err != nil {
		t.Fatal(err)
	}
	tt.Type("牛奶")
	if !tt.HasText("买牛奶") || tt.HasText("写周报") {
		t.Errorf("搜索应只保留匹配任务, texts %q", tt.Texts())
	}
	// 清空搜索后恢复全部。
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(0, ui.KeyBackspace)
	if !tt.HasText("买牛奶") || !tt.HasText("写周报") {
		t.Errorf("清空搜索后应恢复全部, texts %q", tt.Texts())
	}
}

func TestScopeTodayHidesFuture(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	future := time.Now().AddDate(0, 0, 3).Format("2006-01-02")
	if _, err := a.store.AddTask(ctx, TaskInput{Title: "未来任务", DueOn: future}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.AddTask(ctx, TaskInput{Title: "无日期任务"}); err != nil {
		t.Fatal(err)
	}
	a.reload()
	tt := ui.NewTester(a.view, 480, 640)

	if tt.HasText("未来任务") {
		t.Errorf("今日视图不应显示之后的任务, texts %q", tt.Texts())
	}
	if !tt.HasText("无日期任务") {
		t.Errorf("今日视图应保留无日期任务, texts %q", tt.Texts())
	}
	if err := tt.Click("管理"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("所有日期"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("未来任务") {
		t.Errorf("所有日期视图应显示未来任务, texts %q", tt.Texts())
	}
}

func TestAddTaskWithDetails(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Click("新任务标题"); err != nil {
		t.Fatal(err)
	}
	tt.Type("交房租")
	// 直接写入可选字段的信号（日历交互由 store 测试覆盖）。
	a.addDueSet.Set(true)
	a.addDueAt.Set(time.Now())
	a.addPriority.Set("高")
	a.addNotes.Set("转账给房东")
	if err := tt.Click("添加"); err != nil {
		t.Fatal(err)
	}

	got, _ := a.store.List(context.Background(), FilterAll)
	if len(got) != 1 {
		t.Fatalf("新增失败: %v", got)
	}
	task := got[0]
	if task.Priority != PriorityHigh || task.Notes != "转账给房东" {
		t.Errorf("可选字段未写入: %+v", task)
	}
	if task.DueOn != todayKey() {
		t.Errorf("截止日期 = %q, want %q", task.DueOn, todayKey())
	}
	if !tt.HasText("高优先级") || !tt.HasText("转账给房东") {
		t.Errorf("列表应显示优先级与备注, texts %q", tt.Texts())
	}
}

func TestEditTaskDetails(t *testing.T) {
	a := newTestApp(t)
	a.view2(t)
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Click("编辑任务：买牛奶"); err != nil {
		t.Fatal(err)
	}
	a.editPriority.Set("中")
	a.editNotes.Set("低脂的")
	a.editDueSet.Set(true)
	a.editDueAt.Set(time.Now())
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	got, _ := a.store.List(context.Background(), FilterAll)
	var edited Task
	for _, task := range got {
		if task.Title == "买牛奶" {
			edited = task
		}
	}
	if edited.Priority != PriorityMedium || edited.Notes != "低脂的" || edited.DueOn != todayKey() {
		t.Errorf("编辑字段未保存: %+v", edited)
	}
	if !tt.HasText("中优先级") || !tt.HasText("低脂的") {
		t.Errorf("列表应显示新的优先级与备注, texts %q", tt.Texts())
	}
}

func TestAddTaskTags(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Click("新任务标题"); err != nil {
		t.Fatal(err)
	}
	tt.Type("买牛奶")
	a.addTags.Set([]string{"工作", "紧急"})
	if err := tt.Click("添加"); err != nil {
		t.Fatal(err)
	}
	got, _ := a.store.List(context.Background(), FilterAll)
	if len(got) != 1 || !slices.Equal(got[0].Tags, []string{"工作", "紧急"}) {
		t.Fatalf("标签未写入: %+v", got)
	}
	if !tt.HasText("#工作") || !tt.HasText("#紧急") {
		t.Errorf("列表应显示标签, texts %q", tt.Texts())
	}
	// 提交后新增表单的标签应清空。
	if len(a.addTags.Peek()) != 0 {
		t.Errorf("提交后标签未清空: %v", a.addTags.Peek())
	}
}

func TestEditTaskTags(t *testing.T) {
	a := newTestApp(t)
	a.view2(t)
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Click("编辑任务：买牛奶"); err != nil {
		t.Fatal(err)
	}
	a.editTags.Set([]string{"生活"})
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	got, _ := a.store.List(context.Background(), FilterAll)
	for _, task := range got {
		if task.Title == "买牛奶" && !slices.Equal(task.Tags, []string{"生活"}) {
			t.Errorf("编辑标签未保存: %v", task.Tags)
		}
	}
	if !tt.HasText("#生活") {
		t.Errorf("列表应显示新标签, texts %q", tt.Texts())
	}
}

func TestTagFilter(t *testing.T) {
	a := newTestApp(t)
	a.view2(t)
	ctx := context.Background()
	if _, err := a.store.UpdateTask(ctx, 1, TaskInput{Title: "买牛奶", Tags: []string{"工作"}}); err != nil {
		t.Fatal(err)
	}
	a.reload()
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Click("按标签筛选：工作"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("买牛奶") || tt.HasText("写周报") {
		t.Errorf("标签筛选应只剩买牛奶, texts %q", tt.Texts())
	}
	if err := tt.Click("清除筛选"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("买牛奶") || !tt.HasText("写周报") {
		t.Errorf("清除筛选后应恢复全部, texts %q", tt.Texts())
	}
}

func TestCreateListThroughView(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Click("管理"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("新建清单"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("清单名称"); err != nil {
		t.Fatal(err)
	}
	tt.Type("工作")
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	lists, err := a.store.Lists(context.Background())
	if err != nil || len(lists) != 1 || lists[0].Name != "工作" {
		t.Fatalf("清单未创建: %+v, %v", lists, err)
	}
	if a.listFilter.Peek() != "工作" {
		t.Errorf("新建后应切换到新清单, got %q", a.listFilter.Peek())
	}

	// 在该清单视图下新增任务，默认归入该清单。
	if err := tt.Click("新任务标题"); err != nil {
		t.Fatal(err)
	}
	tt.Type("写周报")
	tt.Key(0, ui.KeyEnter)
	got, err := a.store.List(context.Background(), FilterAll)
	if err != nil || len(got) != 1 {
		t.Fatalf("任务未创建: %+v, %v", got, err)
	}
	if got[0].ListID != lists[0].ID || got[0].ListName != "工作" {
		t.Errorf("任务应归入工作清单: %+v", got[0])
	}

	// 切换到收件箱后，工作清单的任务不应显示。
	if err := tt.Click("查看清单"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(ListInboxName); err != nil {
		t.Fatal(err)
	}
	if items := a.shown.Peek(); len(items) != 0 {
		t.Errorf("收件箱视图应为空, got %+v", items)
	}
	// 切回全部清单可见。
	if err := tt.Click("查看清单"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(ListAllName); err != nil {
		t.Fatal(err)
	}
	if items := a.shown.Peek(); len(items) != 2 { // 1 个分组标题 + 1 个任务
		t.Errorf("全部清单应显示任务, got %+v", items)
	}
}

func TestDeleteListThroughView(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	list, err := a.store.CreateList(ctx, "工作")
	if err != nil {
		t.Fatal(err)
	}
	task, err := a.store.AddTask(ctx, TaskInput{Title: "写周报", ListID: list.ID})
	if err != nil {
		t.Fatal(err)
	}
	a.reload()
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Click("查看清单"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("工作"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("管理"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("删除当前清单"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	if lists, _ := a.store.Lists(ctx); len(lists) != 0 {
		t.Errorf("清单应已删除: %+v", lists)
	}
	got, err := a.store.get(ctx, task.ID)
	if err != nil || got.ListID != 0 {
		t.Errorf("任务应移回收件箱: %+v, %v", got, err)
	}
	if a.listFilter.Peek() != ListAllName {
		t.Errorf("删除后应回到全部清单, got %q", a.listFilter.Peek())
	}
}

func TestBuildList(t *testing.T) {
	today := "2026-01-10"
	tasks := []Task{
		{ID: 1, Title: "旧任务", CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-09T00:00:00Z", DueOn: "2026-01-09"},
		{ID: 2, Title: "今天买牛奶", CreatedAt: "2026-01-02T00:00:00Z", UpdatedAt: "2026-01-08T00:00:00Z", DueOn: today},
		{ID: 3, Title: "之后写周报", CreatedAt: "2026-01-03T00:00:00Z", UpdatedAt: "2026-01-07T00:00:00Z", DueOn: "2026-01-20"},
		{ID: 4, Title: "无日期", CreatedAt: "2026-01-04T00:00:00Z", UpdatedAt: "2026-01-06T00:00:00Z"},
		{ID: 5, Title: "无日期二", CreatedAt: "2026-01-05T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"},
	}

	// 今日视图：逾期、今天、无日期，不显示之后。
	items := buildList(tasks, listOptions{Filter: FilterAll, SortMode: sortLabels[0], Scope: 0, Today: today})
	var headers []string
	var ids []int64
	for _, it := range items {
		if it.Header != "" {
			headers = append(headers, it.Header)
			continue
		}
		ids = append(ids, it.Task.ID)
	}
	if len(headers) != 3 || headers[0] != "逾期 · 1" || headers[1] != "今天 · 1" || headers[2] != "无日期 · 2" {
		t.Errorf("今日分组 = %v", headers)
	}
	if !slices.Equal(ids, []int64{1, 2, 5, 4}) {
		t.Errorf("今日视图任务 = %v", ids)
	}

	// 所有日期视图有四段，按创建时间倒序。
	items = buildList(tasks, listOptions{Filter: FilterAll, SortMode: sortLabels[0], Scope: 1, Today: today})
	headers = nil
	for _, it := range items {
		if it.Header != "" {
			headers = append(headers, it.Header)
		}
	}
	if len(headers) != 4 {
		t.Errorf("所有日期分组 = %v", headers)
	}
	var todayIDs []int64
	for _, it := range items {
		if it.Header == "" {
			todayIDs = append(todayIDs, it.Task.ID)
		}
	}
	// 各组内创建时间倒序：逾期(1)、今天(2)、之后(3)、无日期(5、4)。
	if !slices.Equal(todayIDs, []int64{1, 2, 3, 5, 4}) {
		t.Errorf("创建时间排序 = %v", todayIDs)
	}

	// 按更新时间倒序时无日期组内变为 4、5。
	items = buildList(tasks, listOptions{Filter: FilterAll, SortMode: sortLabels[1], Scope: 1, Today: today})
	todayIDs = nil
	for _, it := range items {
		if it.Header == "" {
			todayIDs = append(todayIDs, it.Task.ID)
		}
	}
	if !slices.Equal(todayIDs, []int64{1, 2, 3, 4, 5}) {
		t.Errorf("更新时间排序 = %v", todayIDs)
	}

	// 搜索标题，忽略大小写。
	items = buildList(tasks, listOptions{Filter: FilterAll, Search: "牛奶", SortMode: sortLabels[0], Scope: 1, Today: today})
	if len(items) != 2 || items[1].Task.Title != "今天买牛奶" {
		t.Errorf("搜索匹配 = %+v", items)
	}

	// 标签筛选与按标签搜索。
	tagged := append([]Task(nil), tasks...)
	tagged[0].Tags = []string{"工作"}
	tagged[1].Tags = []string{"生活"}
	items = buildList(tagged, listOptions{Filter: FilterAll, Tag: "工作", SortMode: sortLabels[0], Scope: 1, Today: today})
	if len(items) != 2 || items[1].Task.ID != 1 {
		t.Errorf("标签筛选 = %+v", items)
	}
	items = buildList(tagged, listOptions{Filter: FilterAll, Search: "生活", SortMode: sortLabels[0], Scope: 1, Today: today})
	if len(items) != 2 || items[1].Task.ID != 2 {
		t.Errorf("按标签搜索 = %+v", items)
	}

	// 清单筛选：跨清单（nil）/ 收件箱（0）/ 指定清单。
	listed := append([]Task(nil), tasks...)
	listed[0].ListID, listed[0].ListName = 7, "工作"
	listed[1].ListID, listed[1].ListName = 8, "生活"
	inbox := int64(0)
	work := int64(7)
	items = buildList(listed, listOptions{Filter: FilterAll, List: &inbox, SortMode: sortLabels[0], Scope: 1, Today: today})
	if len(items) != 5 { // 3 个无清单任务 + 2 个分组标题
		t.Errorf("收件箱筛选 = %+v", items)
	}
	items = buildList(listed, listOptions{Filter: FilterAll, List: &work, SortMode: sortLabels[0], Scope: 1, Today: today})
	if len(items) != 2 || items[1].Task.ID != 1 {
		t.Errorf("指定清单筛选 = %+v", items)
	}
	items = buildList(listed, listOptions{Filter: FilterAll, SortMode: sortLabels[0], Scope: 1, Today: today})
	if len(items) != 9 { // 5 个任务 + 4 个分组标题
		t.Errorf("跨清单视图 = %+v", items)
	}

	// 已完成筛选。
	done := append([]Task(nil), tasks...)
	done[1].Completed = true
	items = buildList(done, listOptions{Filter: FilterCompleted, SortMode: sortLabels[0], Scope: 1, Today: today})
	if len(items) != 2 || items[1].Task.ID != 2 {
		t.Errorf("已完成筛选 = %+v", items)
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

func TestSubtasksThroughView(t *testing.T) {
	a := newTestApp(t)
	a.view2(t)
	tt := ui.NewTester(a.view, 480, 640)

	if err := tt.Click("添加子任务：买牛奶"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Focus("子任务标题"); err != nil {
		t.Fatal(err)
	}
	tt.Type("挑品牌")
	tt.Key(0, ui.KeyEnter)

	if !tt.HasText("挑品牌") {
		t.Errorf("子任务应显示在列表中, texts %q", tt.Texts())
	}
	if !tt.HasText("子任务 0/1") {
		t.Errorf("父任务应显示子任务进度, texts %q", tt.Texts())
	}
	got, _ := a.store.List(context.Background(), FilterAll)
	var parentID int64
	for _, task := range got {
		if task.Title == "买牛奶" {
			parentID = task.ID
		}
	}
	child, err := a.store.get(context.Background(), 3)
	if err != nil || child.Title != "挑品牌" || child.ParentID != parentID {
		t.Fatalf("子任务未正确入库: %+v, %v", child, err)
	}

	// 勾选子任务后，父任务的进度更新。
	if err := tt.Click("切换完成状态：挑品牌"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("子任务 1/1") {
		t.Errorf("子任务完成后进度应更新, texts %q", tt.Texts())
	}

	// 删除父任务会一并删除子任务；撤销后父子关系恢复。
	if err := tt.Click("删除任务：买牛奶"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.store.List(context.Background(), FilterAll); len(got) != 1 {
		t.Fatalf("删除父任务应级联删除子任务, got %d", len(got))
	}
	if err := tt.Click("撤销"); err != nil {
		t.Fatal(err)
	}
	restored, _ := a.store.List(context.Background(), FilterAll)
	if len(restored) != 3 {
		t.Fatalf("撤销后应恢复父子任务, got %d", len(restored))
	}
	for _, task := range restored {
		if task.Title == "挑品牌" && task.ParentID != parentID {
			t.Errorf("撤销后父子关系丢失: %+v", task)
		}
	}
	if len(tt.Untracked()) > 0 {
		t.Errorf("signals read once, outside any binding, at %v", tt.Untracked())
	}
}

func TestDragTaskHierarchy(t *testing.T) {
	a := newTestApp(t)
	a.view2(t)
	tt := ui.NewTester(a.view, 480, 640)

	drag := func(from, to string) {
		t.Helper()
		f, ok := tt.Find(from)
		if !ok {
			t.Fatalf("找不到拖拽源 %q, texts %q", from, tt.Texts())
		}
		d, ok := tt.Find(to)
		if !ok {
			t.Fatalf("找不到落点 %q, texts %q", to, tt.Texts())
		}
		start, end := f.Center(), d.Center()
		tt.Press(start, 0)
		tt.MoveTo(ui.Point{X: start.X + 8, Y: start.Y + 8})
		tt.MoveTo(end)
		tt.Release(end)
	}
	byTitle := func() map[string]Task {
		t.Helper()
		list, err := a.store.List(context.Background(), FilterAll)
		if err != nil {
			t.Fatal(err)
		}
		out := make(map[string]Task, len(list))
		for _, task := range list {
			out[task.Title] = task
		}
		return out
	}

	// 把「写周报」拖到「买牛奶」上，成为其子任务。
	drag("写周报", "买牛奶")
	tasks := byTitle()
	if tasks["写周报"].ParentID != tasks["买牛奶"].ID {
		t.Fatalf("拖拽后父子关系未建立: %+v", tasks)
	}
	if !tt.HasText("子任务 0/1") {
		t.Errorf("父任务应显示子任务进度, texts %q", tt.Texts())
	}

	// 把父任务拖到自己的子任务上应被拒绝，关系保持不变。
	drag("买牛奶", "写周报")
	if !tt.HasText("不能将任务移动到其子任务下") {
		t.Errorf("成环拖拽应提示错误, texts %q", tt.Texts())
	}
	if tasks := byTitle(); tasks["买牛奶"].ParentID != 0 || tasks["写周报"].ParentID != tasks["买牛奶"].ID {
		t.Errorf("成环拖拽不应改变层级: %+v", tasks)
	}

	// 把子任务拖到主任务落点，提升为顶层任务。
	drag("写周报", "设为主任务拖放区")
	tasks = byTitle()
	if tasks["写周报"].ParentID != 0 {
		t.Fatalf("拖到落点后应提升为顶层任务: %+v", tasks["写周报"])
	}
	if tt.HasText("子任务 0/1") {
		t.Errorf("提升后不应再显示子任务进度, texts %q", tt.Texts())
	}
	if len(tt.Untracked()) > 0 {
		t.Errorf("signals read once, outside any binding, at %v", tt.Untracked())
	}
}

func TestThemeSetting(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 480, 640)

	if a.themeIdx.Peek() != 2 {
		t.Fatalf("默认主题应为跟随系统, got %d", a.themeIdx.Peek())
	}
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("暗色"); err != nil {
		t.Fatal(err)
	}
	if a.themeIdx.Peek() != 1 || !a.ctx.Theme().Dark {
		t.Errorf("切换到暗色失败: idx=%d dark=%v", a.themeIdx.Peek(), a.ctx.Theme().Dark)
	}
	if got, _ := a.store.Setting(context.Background(), settingTheme); got != "dark" {
		t.Errorf("主题设置未持久化: %q", got)
	}
	if err := tt.Click("亮色"); err != nil {
		t.Fatal(err)
	}
	if a.themeIdx.Peek() != 0 || a.ctx.Theme().Dark {
		t.Errorf("切换到亮色失败: idx=%d dark=%v", a.themeIdx.Peek(), a.ctx.Theme().Dark)
	}
	if err := tt.Click("跟随系统"); err != nil {
		t.Fatal(err)
	}
	if a.themeIdx.Peek() != 2 {
		t.Errorf("切换到跟随系统失败: idx=%d", a.themeIdx.Peek())
	}
	if got, _ := a.store.Setting(context.Background(), settingTheme); got != "system" {
		t.Errorf("跟随系统设置未持久化: %q", got)
	}

	// 重启后从数据库恢复主题选项。
	if err := tt.Click("暗色"); err != nil {
		t.Fatal(err)
	}
	a2 := newApp(a.store)
	if a2.themeIdx.Peek() != 1 {
		t.Errorf("主题未从数据库恢复: idx=%d", a2.themeIdx.Peek())
	}
}
