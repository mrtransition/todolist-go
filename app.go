// 原生 UI 视图层：与 Web 版前端同构的功能区——标题、输入、搜索、筛选、
// 任务列表、底部统计与清除、删除确认弹窗。
//
// v2 起补充：标题搜索、创建/更新时间排序、今日与全部日期两种视图、
// 截止日期与优先级备注、删除撤销。
package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 筛选段索引：0 全部 / 1 未完成 / 2 已完成。
var filters = []Filter{FilterAll, FilterActive, FilterCompleted}

// 日期范围：0 今日 / 1 所有日期。今日视图包含逾期、今天与无日期任务。
var scopes = []string{"今日", "所有日期"}

// 排序方式，直接作为下拉框的显示值。
var sortLabels = []string{"按创建时间", "按更新时间"}

// 优先级选项，顺序与优先级标签一致。
var priorityLabels = []string{"无", "高", "中", "低"}

// 主题选项：显示文案与持久化取值一一对应。
var (
	themeLabels = []string{"亮色", "暗色", "跟随系统"}
	themeValues = []string{"light", "dark", "system"}
)

// 分组标题。
const (
	headerOverdue = "逾期"
	headerToday   = "今天"
	headerLater   = "之后"
	headerNone    = "无日期"
)

// listItem 是列表中的一行：任务（含层级深度），或分组标题（Header 非空）。
type listItem struct {
	Task   Task
	Header string
	Depth  int
}

// taskDragID 是拖拽任务行时携带的任务 ID（与普通 int64 落点区分）。
type taskDragID int64

// listOptions 决定任务如何筛选、搜索、排序与分组。
type listOptions struct {
	Filter   Filter
	Search   string
	Tag      string // 只显示带此标签的任务
	List     *int64 // nil 表示跨清单；0 表示收件箱，>0 表示指定清单
	SortMode string
	Scope    int
	Today    string // 本地日期 YYYY-MM-DD
}

// app 是窗口的状态，全部为信号；视图运行一次，之后只随信号更新。
type app struct {
	store *TaskStore
	win   *mygo.Window
	ctx   *ui.Context // 窗口服务（Toast 等），视图运行时取得

	all       *ui.Signal[[]Task]   // 全量任务，写操作后整体刷新
	shown     *ui.Memo[[]listItem] // 搜索/筛选/排序/分组后的展示列表
	active    *ui.Memo[int]        // 未完成数量
	completed *ui.Memo[int]        // 已完成数量
	overdue   *ui.Memo[int]        // 逾期未完成数量

	filter    *ui.Signal[int]      // 筛选段索引
	scope     *ui.Signal[int]      // 日期范围段索引
	search    *ui.Signal[string]   // 标题搜索词
	tagFilter *ui.Signal[string]   // 标签筛选（空表示全部）
	sortMode  *ui.Signal[string]   // 排序方式
	draft     *ui.Signal[string]   // 新任务输入
	addError  *ui.Signal[string]   // 新增校验错误
	knownTags *ui.Signal[[]string] // 已用标签，作为输入建议

	// 清单。
	lists         *ui.Signal[[]TaskList] // 全部清单
	listOptions   *ui.Signal[[]string]   // 筛选下拉：全部清单 / 收件箱 / 各清单
	assignOptions *ui.Signal[[]string]   // 指派下拉：收件箱 / 各清单
	listFilter    *ui.Signal[string]     // 当前查看的清单
	addList       *ui.Signal[string]     // 新任务所属清单
	editList      *ui.Signal[string]     // 编辑中的任务所属清单
	askList       *ui.Signal[bool]       // 新建 / 重命名清单弹窗
	listName      *ui.Signal[string]     // 清单名输入
	listError     *ui.Signal[string]     // 清单校验错误
	listEditID    *ui.Signal[int64]      // 0 新建，>0 重命名
	askDeleteList *ui.Signal[bool]       // 删除清单确认
	deleteListID  *ui.Signal[int64]

	// 新增表单的可选字段。
	addDueAt    *ui.Signal[time.Time]
	addDueSet   *ui.Signal[bool]
	addPriority *ui.Signal[string]
	addNotes    *ui.Signal[string]
	addTags     *ui.Signal[[]string]

	// 行内编辑。
	editing      *ui.Signal[int64] // 正在编辑的任务 ID（-1 表示无）
	editDraft    *ui.Signal[string]
	editError    *ui.Signal[string]
	editDueAt    *ui.Signal[time.Time]
	editDueSet   *ui.Signal[bool]
	editPriority *ui.Signal[string]
	editNotes    *ui.Signal[string]
	editTags     *ui.Signal[[]string]

	askDelete *ui.Signal[bool] // 删除确认弹窗
	deleteID  *ui.Signal[int64]
	askClear  *ui.Signal[bool] // 清除已完成确认弹窗

	// 窗口与托盘设置。
	askSettings    *ui.Signal[bool]
	closeToTray    *ui.Signal[bool]
	minimizeToTray *ui.Signal[bool]
	tray           *mygo.Tray
	quitting       bool // 正在退出：关闭窗口不再隐藏到托盘

	// 日常区与维护区的分离：高级新增字段折叠，范围/排序/清单管理放进「管理」弹窗。
	showFields *ui.Signal[bool] // 是否展开新增任务的高级字段
	manage     *ui.Signal[bool] // 管理弹窗

	// 子任务：在某个父任务行下展开输入框。
	addingSub *ui.Signal[int64] // 正在添加子任务的父任务 ID（-1 表示无）
	subDraft  *ui.Signal[string]
	subError  *ui.Signal[string]

	// 拖拽调整层级：正在拖的任务、悬停的目标行，以及主任务落点高亮。
	dragging   *ui.Signal[int64] // 正在拖拽的任务 ID（-1 表示无）
	dropTarget *ui.Signal[int64] // 悬停的任务行 ID（-1 表示无）
	dropMain   *ui.Signal[bool]  // 是否悬停在「设为主任务」落点上

	// 外观主题：亮色 / 暗色 / 跟随系统。
	themeIdx *ui.Signal[int]
}

// 设置项键名与默认值。
const (
	settingCloseToTray    = "close_to_tray"
	settingMinimizeToTray = "minimize_to_tray"
	settingTheme          = "theme"

	defaultCloseToTray    = true  // 关闭窗口默认隐藏到托盘
	defaultMinimizeToTray = false // 最小化默认仍进任务栏
)

// newApp 建立应用状态并预载入当前任务。
func newApp(store *TaskStore) *app {
	now := time.Now()
	a := &app{
		store:          store,
		all:            ui.NewSignalFunc([]Task(nil), nil),
		filter:         ui.NewSignal(0),
		scope:          ui.NewSignal(0), // 默认今日视图
		search:         ui.NewSignal(""),
		tagFilter:      ui.NewSignal(""),
		sortMode:       ui.NewSignal(sortLabels[0]),
		knownTags:      ui.NewSignalFunc([]string(nil), nil),
		lists:          ui.NewSignalFunc([]TaskList(nil), nil),
		listOptions:    ui.NewSignalFunc([]string(nil), nil),
		assignOptions:  ui.NewSignalFunc([]string(nil), nil),
		listFilter:     ui.NewSignal(ListAllName),
		addList:        ui.NewSignal(ListInboxName),
		editList:       ui.NewSignal(ListInboxName),
		askList:        ui.NewSignal(false),
		listName:       ui.NewSignal(""),
		listError:      ui.NewSignal(""),
		listEditID:     ui.NewSignal[int64](0),
		askDeleteList:  ui.NewSignal(false),
		deleteListID:   ui.NewSignal[int64](0),
		draft:          ui.NewSignal(""),
		addError:       ui.NewSignal(""),
		addDueAt:       ui.NewSignal(now),
		addDueSet:      ui.NewSignal(false),
		addPriority:    ui.NewSignal(priorityLabels[0]),
		addNotes:       ui.NewSignal(""),
		addTags:        ui.NewSignalFunc([]string(nil), nil),
		editing:        ui.NewSignal[int64](-1),
		editDraft:      ui.NewSignal(""),
		editError:      ui.NewSignal(""),
		editDueAt:      ui.NewSignal(now),
		editDueSet:     ui.NewSignal(false),
		editPriority:   ui.NewSignal(priorityLabels[0]),
		editNotes:      ui.NewSignal(""),
		editTags:       ui.NewSignalFunc([]string(nil), nil),
		askDelete:      ui.NewSignal(false),
		deleteID:       ui.NewSignal[int64](-1),
		askClear:       ui.NewSignal(false),
		askSettings:    ui.NewSignal(false),
		closeToTray:    ui.NewSignal(settingBool(store, settingCloseToTray, defaultCloseToTray)),
		minimizeToTray: ui.NewSignal(settingBool(store, settingMinimizeToTray, defaultMinimizeToTray)),
		showFields:     ui.NewSignal(false),
		manage:         ui.NewSignal(false),
		addingSub:      ui.NewSignal[int64](-1),
		subDraft:       ui.NewSignal(""),
		subError:       ui.NewSignal(""),
		dragging:       ui.NewSignal[int64](-1),
		dropTarget:     ui.NewSignal[int64](-1),
		dropMain:       ui.NewSignal(false),
		themeIdx:       ui.NewSignal(themeIndex(settingString(store, settingTheme, "system"))),
	}
	if tags, err := store.Tags(context.Background()); err == nil {
		a.knownTags.Set(tags)
	}
	a.shown = ui.NewMemoFunc(func() []listItem {
		return buildList(a.all.Get(), listOptions{
			Filter:   filters[a.filter.Get()],
			Search:   a.search.Get(),
			Tag:      a.tagFilter.Get(),
			List:     a.listIDFor(a.listFilter.Get()),
			SortMode: a.sortMode.Get(),
			Scope:    a.scope.Get(),
			Today:    todayKey(),
		})
	}, itemsEqual)
	a.active = ui.NewMemoFunc(func() int {
		n := 0
		for _, t := range a.all.Get() {
			if !t.Completed {
				n++
			}
		}
		return n
	}, intEqual)
	a.completed = ui.NewMemoFunc(func() int {
		n := 0
		for _, t := range a.all.Get() {
			if t.Completed {
				n++
			}
		}
		return n
	}, intEqual)
	a.overdue = ui.NewMemoFunc(func() int {
		today := todayKey()
		n := 0
		for _, t := range a.all.Get() {
			if !t.Completed && isOverdue(t.DueOn, today) {
				n++
			}
		}
		return n
	}, intEqual)
	a.refreshLists()
	return a
}

func intEqual(a, b int) bool { return a == b }

// itemsEqual 比较两行列表内容（Task 含标签切片，不能直接用 ==）。
func itemsEqual(x, y []listItem) bool {
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		a, b := x[i], y[i]
		if a.Header != b.Header || a.Depth != b.Depth ||
			a.Task.ID != b.Task.ID ||
			a.Task.Title != b.Task.Title ||
			a.Task.Completed != b.Task.Completed ||
			a.Task.DueOn != b.Task.DueOn ||
			a.Task.Priority != b.Task.Priority ||
			a.Task.Notes != b.Task.Notes ||
			a.Task.ListID != b.Task.ListID ||
			a.Task.ListName != b.Task.ListName ||
			a.Task.ParentID != b.Task.ParentID ||
			a.Task.SubtaskTotal != b.Task.SubtaskTotal ||
			a.Task.SubtaskDone != b.Task.SubtaskDone ||
			a.Task.CreatedAt != b.Task.CreatedAt ||
			a.Task.UpdatedAt != b.Task.UpdatedAt ||
			!slices.Equal(a.Task.Tags, b.Task.Tags) {
			return false
		}
	}
	return true
}

// buildList 按选项筛选、搜索、排序并分组任务。
//
// 分组顺序：逾期、今天、之后、无日期。今日视图只显示逾期、今天与无日期，
// 让没有截止日期的旧任务依旧可见；之后的任务切到“所有日期”查看。
// 子任务跟随父任务显示在同一分组内，并按层级缩进。
func buildList(tasks []Task, o listOptions) []listItem {
	q := strings.ToLower(strings.TrimSpace(o.Search))
	byID := make(map[int64]Task, len(tasks))
	for _, t := range tasks {
		byID[t.ID] = t
	}
	children := make(map[int64][]Task)
	for _, t := range tasks {
		if t.ParentID == 0 || t.ParentID == t.ID {
			continue
		}
		if _, ok := byID[t.ParentID]; ok {
			children[t.ParentID] = append(children[t.ParentID], t)
		}
	}
	for id := range children {
		sortTasks(children[id], o.SortMode)
	}
	var kept []Task
	for _, t := range tasks {
		if t.ParentID != 0 && t.ParentID != t.ID {
			if _, ok := byID[t.ParentID]; ok {
				continue // 子任务不是独立的顶层行，随父任务展示。
			}
		}
		if o.Filter == FilterActive && t.Completed {
			continue
		}
		if o.Filter == FilterCompleted && !t.Completed {
			continue
		}
		if o.Tag != "" && !slices.Contains(t.Tags, o.Tag) {
			continue
		}
		if o.List != nil && t.ListID != *o.List {
			continue
		}
		if q != "" && !matchesTask(t, q) && !subtreeMatches(t.ID, q, children, map[int64]bool{}) {
			continue
		}
		bucket := dueBucket(t.DueOn, o.Today)
		if o.Scope == 0 && bucket == 2 { // 今日视图不显示“之后”。
			continue
		}
		kept = append(kept, t)
	}
	sortTasks(kept, o.SortMode)

	// 今日视图：逾期、今天、无日期；所有日期视图：四段全要。
	buckets := []int{0, 1, 2, 3}
	if o.Scope == 0 {
		buckets = []int{0, 1, 3}
	}
	labels := []string{headerOverdue, headerToday, headerLater, headerNone}
	var out []listItem
	for _, b := range buckets {
		var group []Task
		for _, t := range kept {
			if dueBucket(t.DueOn, o.Today) == b {
				group = append(group, t)
			}
		}
		if len(group) == 0 {
			continue
		}
		out = append(out, listItem{
			Header: fmt.Sprintf("%s · %d", labels[b], len(group)),
			Task:   Task{ID: -int64(b) - 1}, // 负数 ID 作为稳定的分组标题键。
		})
		var walk func(t Task, depth int)
		walk = func(t Task, depth int) {
			out = append(out, listItem{Task: t, Depth: depth})
			for _, c := range children[t.ID] {
				if o.Filter == FilterActive && c.Completed {
					continue
				}
				if o.Filter == FilterCompleted && !c.Completed {
					continue
				}
				walk(c, depth+1)
			}
		}
		for _, t := range group {
			walk(t, 0)
		}
	}
	return out
}

// subtreeMatches 报告以 id 为根的子树中是否有标题或标签匹配 q 的任务。
func subtreeMatches(id int64, q string, children map[int64][]Task, seen map[int64]bool) bool {
	if seen[id] {
		return false
	}
	seen[id] = true
	for _, c := range children[id] {
		if matchesTask(c, q) || subtreeMatches(c.ID, q, children, seen) {
			return true
		}
	}
	return false
}

// matchesTask 报告标题或标签是否包含小写化的查询词 q。
func matchesTask(t Task, q string) bool {
	if strings.Contains(strings.ToLower(t.Title), q) {
		return true
	}
	for _, tag := range t.Tags {
		if strings.Contains(strings.ToLower(tag), q) {
			return true
		}
	}
	return false
}

// sortTasks 原地排序：按创建或更新时间倒序，同一时间按 ID 倒序。
func sortTasks(tasks []Task, mode string) {
	slices.SortStableFunc(tasks, func(x, y Task) int {
		xs, ys := x.CreatedAt, y.CreatedAt
		if mode == sortLabels[1] {
			xs, ys = x.UpdatedAt, y.UpdatedAt
		}
		if xs != ys {
			if xs > ys {
				return -1
			}
			return 1
		}
		switch {
		case x.ID > y.ID:
			return -1
		case x.ID < y.ID:
			return 1
		default:
			return 0
		}
	})
}

// dueBucket 返回截止日期所属分组：0 逾期 / 1 今天 / 2 之后 / 3 无日期。
func dueBucket(due, today string) int {
	if due == "" {
		return 3
	}
	switch {
	case due < today:
		return 0
	case due == today:
		return 1
	default:
		return 2
	}
}

// isOverdue 报告截止日期是否早于今天。
func isOverdue(due, today string) bool {
	return due != "" && due < today
}

// todayKey 返回本地日期 YYYY-MM-DD。
func todayKey() string { return time.Now().Format("2006-01-02") }

// reload 从数据库重新载入全量任务并更新信号。
func (a *app) reload() {
	list, err := a.store.List(context.Background(), FilterAll)
	if err != nil {
		a.toastErr(err)
		return
	}
	a.all.Set(list)
	if tags, err := a.store.Tags(context.Background()); err == nil {
		a.knownTags.Set(tags)
	}
	a.refreshLists()
}

// refreshLists 从数据库重载清单，并刷新两个下拉框的选项。
func (a *app) refreshLists() {
	lists, err := a.store.Lists(context.Background())
	if err != nil {
		a.toastErr(err)
		return
	}
	a.lists.Set(lists)

	names := make([]string, 0, len(lists)+2)
	names = append(names, ListAllName, ListInboxName)
	assign := make([]string, 0, len(lists)+1)
	assign = append(assign, ListInboxName)
	for _, l := range lists {
		names = append(names, l.Name)
		assign = append(assign, l.Name)
	}
	a.listOptions.Set(names)
	a.assignOptions.Set(assign)
	// 清单被删除或改名后，让选择回落到仍然存在的项。
	if !slices.Contains(names, a.listFilter.Peek()) {
		a.listFilter.Set(ListAllName)
	}
	if !slices.Contains(assign, a.addList.Peek()) {
		a.addList.Set(ListInboxName)
	}
	if !slices.Contains(assign, a.editList.Peek()) {
		a.editList.Set(ListInboxName)
	}
}

// listIDFor 把清单名转成过滤值：全部清单返回 nil，收件箱返回 0，其余返回清单 ID。
func (a *app) listIDFor(name string) *int64 {
	if name == "" || name == ListAllName {
		return nil
	}
	if name == ListInboxName {
		id := int64(0)
		return &id
	}
	for _, l := range a.lists.Peek() {
		if l.Name == name {
			id := l.ID
			return &id
		}
	}
	return nil
}

// assignListID 返回把任务指派到 name 时的 list_id；未知清单落回收件箱。
func (a *app) assignListID(name string) int64 {
	if id := a.listIDFor(name); id != nil {
		return *id
	}
	return 0
}

// listNameByID 返回清单 ID 对应的名称，收件箱返回空串之外的值不会用于展示。
func (a *app) listNameByID(id int64) string {
	for _, l := range a.lists.Peek() {
		if l.ID == id {
			return l.Name
		}
	}
	return ""
}

// view 组装主窗口界面，运行一次。
func (a *app) view() {
	a.ctx = ui.Current()
	a.applyTheme(a.themeIdx.Peek())
	ui.Watch(func() int { return a.themeIdx.Get() }, func(idx, _ int) {
		a.applyTheme(idx)
		a.saveStringSetting(settingTheme, themeValues[idx])
	})

	// 查看某个清单时，新任务默认加入该清单；仍可在新增区改选。
	ui.Watch(func() string { return a.listFilter.Get() }, func(name, _ string) {
		if name != ListAllName && name != ListInboxName {
			a.addList.Set(name)
		}
	})

	ui.Column().Style(page).Children(func() {
		// 标题区：标题与日期紧凑成一组，右侧是设置入口。
		ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Gap(2)).Children(func() {
				ui.Text("我的待办").Style(titleStyle)
				ui.Text(func() string {
					line := todayText()
					if n := a.overdue.Get(); n > 0 {
						line += fmt.Sprintf(" · %d 项已逾期", n)
					}
					return line
				}).Style(muted)
			})
			ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
				ui.Button("管理").
					Style(headerButton).
					OnClick(func() { a.manage.Set(true) })
				ui.Button("设置").
					Style(headerButton).
					OnClick(func() { a.askSettings.Set(true) })
			})
		})

		a.addForm()
		a.toolbar()
		a.listArea()
		a.footer()
	})

	// 删除确认。
	ui.AlertDialog(a.askDelete,
		func() string { return "删除任务" },
		func() string {
			return fmt.Sprintf("确定删除「%s」吗？删除后可在提示中撤销。", a.taskTitle(a.deleteID.Get()))
		},
		ui.AlertButton{Label: "取消", OnClick: func() { a.askDelete.Set(false) }},
		ui.AlertButton{Label: "删除", Destructive: true, OnClick: a.confirmDelete},
	)
	// 清除已完成确认。
	ui.AlertDialog(a.askClear,
		"清除已完成任务",
		"确定清除所有已完成任务吗？",
		ui.AlertButton{Label: "取消", OnClick: func() { a.askClear.Set(false) }},
		ui.AlertButton{Label: "清除", Destructive: true, OnClick: a.confirmClear},
	)
	// 管理：日期范围、排序、清单维护与清理等低频操作集中在这里。
	ui.Dialog(a.manage, func(panel ui.Element) {
		ui.Text("管理").Style(s.FontSize(18), s.FontWeight(s.Bold))
		ui.Text("低频操作集中在此，日常列表保持清爽。").Style(muted)
		ui.Divider()
		ui.Column().Style(s.Gap(16)).Children(func() {
			ui.Column().Style(s.Gap(6)).Children(func() {
				ui.Text("日期范围").Style(settingHint)
				ui.Segmented(a.scope, scopes...).Label("日期范围")
			})
			ui.Column().Style(s.Gap(6)).Children(func() {
				ui.Text("排序").Style(settingHint)
				ui.Select(a.sortMode, sortLabels).
					Label("排序").
					Style(s.MaxWidth(160), s.MaxHeight(32))
			})
			ui.Column().Style(s.Gap(6)).Children(func() {
				ui.Text("清单").Style(settingHint)
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Button("新建清单").Style(footerButton).OnClick(func() {
						a.manage.Set(false)
						a.openListDialog(0)
					})
					ui.Show(func() bool {
						name := a.listFilter.Get()
						return name != ListAllName && name != ListInboxName
					}, func() {
						ui.Button("重命名当前清单").Style(footerButton).OnClick(func() {
							name := a.listFilter.Peek()
							for _, l := range a.lists.Peek() {
								if l.Name == name {
									a.manage.Set(false)
									a.openListDialog(l.ID)
									return
								}
							}
						})
						ui.Button("删除当前清单").Style(deleteAction).OnClick(func() {
							if id := a.listIDFor(a.listFilter.Peek()); id != nil && *id != 0 {
								a.manage.Set(false)
								a.deleteListID.Set(*id)
								a.askDeleteList.Set(false)
								a.askDeleteList.Set(true)
							}
						})
					})
				})
			})
			ui.Divider()
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Button("清除已完成").
					Style(footerButton).
					Disabled(func() bool { return a.completed.Get() == 0 }).
					OnClick(func() { a.manage.Set(false); a.askClear.Set(false); a.askClear.Set(true) })
				ui.Spacer()
				ui.Text(func() string {
					return fmt.Sprintf("已完成 %d 项", a.completed.Get())
				}).Style(settingHint)
			})
		})
		ui.Row().Style(s.Justify(s.End)).Children(func() {
			ui.PrimaryButton("完成").OnClick(func() { a.manage.Set(false) })
		})
	})
	// 新建 / 重命名清单。
	ui.Dialog(a.askList, func(panel ui.Element) {
		ui.Text(func() string {
			if a.listEditID.Get() > 0 {
				return "重命名清单"
			}
			return "新建清单"
		}).Style(s.FontSize(18), s.FontWeight(s.Bold))
		ui.Text("任务可以分别归入不同清单，全部清单视图会一并显示。").Style(muted)
		ui.Divider()
		ui.TextInput(a.listName).
			Placeholder("例如：工作、家务、读书").
			OnSubmit(a.saveList).
			Label("清单名称").
			Style(s.MinHeight(32))
		ui.Show(func() bool { return a.listError.Get() != "" }, func() {
			ui.Text(func() string { return a.listError.Get() }).Style(dangerText)
		})
		ui.Row().Style(s.Justify(s.End), s.Gap(8)).Children(func() {
			ui.Button("取消").OnClick(func() { a.askList.Set(false); a.listError.Set("") })
			ui.PrimaryButton("保存").OnClick(a.saveList)
		})
	})
	// 删除清单确认。
	ui.AlertDialog(a.askDeleteList,
		"删除清单",
		func() string {
			return fmt.Sprintf("确定删除清单「%s」吗？其中的任务会移回收件箱。", a.listNameByID(a.deleteListID.Get()))
		},
		ui.AlertButton{Label: "取消", OnClick: func() { a.askDeleteList.Set(false) }},
		ui.AlertButton{Label: "删除", Destructive: true, OnClick: a.confirmDeleteList},
	)
	// 设置：外观主题、窗口关闭 / 最小化时是否隐藏到托盘。
	ui.Dialog(a.askSettings, func(panel ui.Element) {
		ui.Text("设置").Style(s.FontSize(18), s.FontWeight(s.Bold))
		ui.Text("外观、窗口与托盘").Style(muted)
		ui.Divider()
		ui.Column().Style(s.Gap(16)).Children(func() {
			ui.Column().Style(s.Gap(6)).Children(func() {
				ui.Text("主题").Style(settingHint)
				ui.Segmented(a.themeIdx, themeLabels...).
					FillEqually().
					Label("主题")
				ui.Text("选择亮色、暗色，或跟随系统外观自动切换。").
					Style(settingHint)
			})
			ui.Divider()
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Switch(a.closeToTray, "关闭窗口时隐藏到托盘").
					OnChange(func() {
						a.saveBoolSetting(settingCloseToTray, a.closeToTray.Peek())
					})
				ui.Text("开启后点击关闭按钮只会隐藏窗口，可从托盘菜单退出应用。").
					Style(settingHint)
			})
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Switch(a.minimizeToTray, "最小化窗口时隐藏到托盘").
					OnChange(func() {
						a.saveBoolSetting(settingMinimizeToTray, a.minimizeToTray.Peek())
					})
				ui.Text("开启后最小化会隐藏任务栏窗口，点击托盘图标即可恢复。").
					Style(settingHint)
			})
		})
		ui.Row().Style(s.Justify(s.End)).Children(func() {
			ui.PrimaryButton("完成").OnClick(func() { a.askSettings.Set(false) })
		})
	})
}

// addForm 渲染新增区：默认只有标题一行，可选字段按需展开。
func (a *app) addForm() {
	ui.Column().Style(s.Gap(6)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.TextInput(a.draft).
				Placeholder("要做点什么？").
				OnSubmit(a.addTask).
				Label("新任务标题").
				Style(s.Grow(1), s.MinHeight(36))
			ui.PrimaryButton("添加").Style(addButton).OnClick(a.addTask)
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(func() string {
				if a.showFields.Get() {
					return "收起选项"
				}
				return "更多选项"
			}).Style(footerButton).OnClick(func() { a.showFields.Set(!a.showFields.Peek()) })
			ui.Show(func() bool { return !a.showFields.Get() }, func() {
				ui.Text("截止日期、优先级、清单、备注与标签").
					Style(settingHint)
			})
		})
		ui.Show(func() bool { return a.showFields.Get() }, func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				duePicker(a.addDueAt, a.addDueSet, "截止日期")
				ui.Select(a.addPriority, priorityLabels).
					Label("优先级").
					Style(s.MinWidth(92), s.MaxHeight(32))
				ui.Select(a.addList, a.assignOptions).
					Label("清单").
					Style(s.MinWidth(110), s.MaxHeight(32))
				ui.TextInput(a.addNotes).
					Placeholder("备注（可选）").
					Label("备注").
					Style(s.Grow(1), s.MinHeight(32))
			})
			ui.TokenField(a.addTags, a.knownTags).
				Placeholder("标签（回车添加，可留空）").
				Label("标签").
				Style(s.MinHeight(32))
		})
		ui.Show(func() bool { return a.addError.Get() != "" }, func() {
			ui.Text(func() string { return a.addError.Get() }).Style(dangerText)
		})
	})
}

// openListDialog 打开新建（id 为 0）或重命名清单弹窗，并预填名称。
func (a *app) openListDialog(id int64) {
	a.listEditID.Set(id)
	a.listError.Set("")
	if id > 0 {
		a.listName.Set(a.listNameByID(id))
	} else {
		a.listName.Set("")
	}
	a.askList.Set(false)
	a.askList.Set(true)
}

// saveList 保存清单的新建或重命名。
func (a *app) saveList() {
	name := a.listName.Get()
	if id := a.listEditID.Peek(); id > 0 {
		old := a.listNameByID(id)
		if _, err := a.store.RenameList(context.Background(), id, name); err != nil {
			a.listError.Set(err.Error())
			return
		}
		a.renameListSelection(old, name)
	} else {
		created, err := a.store.CreateList(context.Background(), name)
		if err != nil {
			a.listError.Set(err.Error())
			return
		}
		// 新建后直接切到该清单，方便继续添加任务。
		a.listFilter.Set(created.Name)
	}
	a.askList.Set(false)
	a.listError.Set("")
	a.reload()
}

// renameListSelection 让筛选、指派与编辑下拉跟随清单改名。
func (a *app) renameListSelection(old, name string) {
	if old == "" || old == name {
		return
	}
	if a.listFilter.Peek() == old {
		a.listFilter.Set(name)
	}
	if a.addList.Peek() == old {
		a.addList.Set(name)
	}
	if a.editList.Peek() == old {
		a.editList.Set(name)
	}
}

// confirmDeleteList 删除清单，任务移回收件箱。
func (a *app) confirmDeleteList() {
	a.askDeleteList.Set(false)
	id := a.deleteListID.Get()
	if err := a.store.RemoveList(context.Background(), id); err != nil {
		a.toastErr(err)
		return
	}
	if cur := a.listIDFor(a.listFilter.Peek()); cur != nil && *cur == id {
		a.listFilter.Set(ListAllName)
	}
	a.reload()
	a.toast("清单已删除，任务已移回收件箱")
}

// toolbar 渲染搜索框与清单切换。
func (a *app) toolbar() {
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.SearchField(a.search).
			Placeholder("搜索任务标题或标签").
			Label("搜索任务").
			Style(s.Grow(1), s.MinHeight(32))
		ui.Select(a.listFilter, a.listOptions).
			Label("查看清单").
			Style(s.MinWidth(120), s.MaxHeight(32))
	})
}

// listArea 渲染状态筛选行与任务列表卡片。
func (a *app) listArea() {
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Segmented(a.filter, "全部", "未完成", "已完成").
			FillEqually().
			Style(s.Grow(1)).
			Label("任务筛选")
	})

	ui.Show(func() bool { return a.tagFilter.Get() != "" }, func() {
		ui.Row().Style(tagFilterRow).Children(func() {
			ui.Text(func() string { return "标签：" + a.tagFilter.Get() }).Style(tagFilterText)
			ui.Spacer()
			ui.Button("清除筛选").
				Style(footerButton).
				OnClick(func() { a.tagFilter.Set("") })
		})
	})

	ui.Row().
		Style(s.Of(mainDropZone, s.When(func() bool {
			return a.dragging.Get() >= 0 && a.dropMain.Get()
		}, s.Background(s.Palette.SurfaceHover), s.BorderColor(s.Palette.Accent)))).
		Label("设为主任务拖放区").
		OnDragOver(func(_ taskDragID, over bool) {
			if a.dropMain.Peek() != over {
				a.dropMain.Set(over)
			}
		}).
		OnDrop(func(src taskDragID, _ ui.Point) {
			a.clearDrag()
			a.moveTaskParent(int64(src), 0)
		}).
		Children(func() {
			ui.Text(func() string {
				if a.dragging.Get() >= 0 {
					return "松开鼠标：将任务设为主任务"
				}
				return "拖动任务可调整层级：拖到其他任务上设为子任务，拖到此处设为主任务"
			}).Style(mainDropText)
		})

	ui.Column().Style(listCard).Children(func() {
		ui.Show(func() bool { return len(a.shown.Get()) == 0 }, func() {
			ui.Column().Style(emptyWrap).Children(func() {
				ui.Text(func() string { return a.emptyText() }).Style(emptyTitle)
				ui.Text(func() string { return a.emptyHint() }).Style(emptyHintStyle)
			})
		}, func() {
			ui.List(a.shown, func(it listItem) int64 { return it.Task.ID }, a.taskRow).
				Header(func(it listItem) bool { return it.Header != "" }).
				RowLabel(func(it listItem) string {
					if it.Header != "" {
						return it.Header
					}
					return it.Task.Title
				}).
				Style(s.Grow(1)).
				Label("任务列表")
		})
	})
}

// footer 渲染底部统计。
func (a *app) footer() {
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Textf("还有 %d 项未完成", a.active).Style(muted)
		ui.Spacer()
		ui.Text("范围、排序与清单管理在「管理」中").Style(settingHint)
	})
}

// duePicker 渲染截止日期按钮：点击打开日历，可清除日期。
func duePicker(date *ui.Signal[time.Time], set *ui.Signal[bool], empty string) ui.Element {
	open := ui.NewSignal(false)
	btn := ui.Button(func() string {
		if !set.Get() {
			return empty
		}
		return date.Get().Format("2006-01-02")
	}).Style(dateButton).
		Label("选择截止日期").
		OnClick(func() { open.Set(!open.Peek()) })
	ui.Popover(btn, open, func(panel ui.Element) {
		ui.Column().Style(s.Gap(6)).Children(func() {
			ui.Calendar(date).OnChoose(func(day time.Time) {
				date.Set(day)
				set.Set(true)
				open.Set(false)
			})
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Button("今天").Style(pickerButton).OnClick(func() {
					date.Set(time.Now())
					set.Set(true)
					open.Set(false)
				})
				ui.Button("清除").Style(pickerButton).OnClick(func() {
					set.Set(false)
					open.Set(false)
				})
			})
		})
	})
	return btn
}

// taskRow 渲染一行：分组标题或任务（含编辑态）。
func (a *app) taskRow(it listItem, _ ui.ListRow) {
	if it.Header != "" {
		ui.Row().Style(sectionRow).Children(func() {
			ui.Text(it.Header).Style(sectionText)
		})
		return
	}
	t := it.Task
	today := todayKey()

	ui.Show(func() bool { return a.editing.Get() == t.ID }, func() {
		// 编辑行：标题、日期、优先级、备注 + 保存/取消。
		save := func() { a.saveEdit(t.ID) }
		cancel := func() { a.editing.Set(-1); a.editError.Set("") }
		ui.Column().Style(editRow).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.TextInput(a.editDraft).
					OnSubmit(save).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEscape {
							cancel()
							return true
						}
						return false
					}).
					Label("编辑任务标题").
					Style(s.Grow(1), s.MinHeight(32))
				ui.PrimaryButton("保存").OnClick(save)
				ui.Button("取消").OnClick(cancel)
			})
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				duePicker(a.editDueAt, a.editDueSet, "无截止日期")
				ui.Select(a.editPriority, priorityLabels).
					Label("优先级").
					Style(s.MinWidth(92), s.MaxHeight(32))
				ui.Select(a.editList, a.assignOptions).
					Label("清单").
					Style(s.MinWidth(110), s.MaxHeight(32))
			})
			ui.TokenField(a.editTags, a.knownTags).
				Placeholder("标签（回车添加）").
				Label("标签").
				Style(s.MinHeight(32))
			ui.TextArea(a.editNotes).
				Lines(2, 5).
				Placeholder("备注").
				Label("任务备注").
				Style(s.Width(s.Fill))
			ui.Show(func() bool { return a.editError.Get() != "" }, func() {
				ui.Text(func() string { return a.editError.Get() }).Style(dangerText)
			})
		})
	}, func() {
		// 普通行：勾选框 + 标题/备注/元信息 + 行内操作；子任务可展开输入框。
		rowStyle := taskRowStyle
		if it.Depth > 0 {
			rowStyle = s.Of(taskRowStyle, s.PaddingLeft(34))
		}
		rowStyle = s.Of(rowStyle, s.When(func() bool {
			return a.dragging.Get() >= 0 && a.dropTarget.Get() == t.ID
		}, s.Background(s.Palette.SurfaceHover), s.BorderColor(s.Palette.Accent)))
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			ui.Row().
				Style(rowStyle).
				Drag(taskDragID(t.ID)).
				OnDragging(func(on bool) {
					if on {
						a.dropTarget.Set(-1)
						a.dropMain.Set(false)
						a.dragging.Set(t.ID)
					} else if a.dragging.Peek() == t.ID {
						a.clearDrag()
					}
				}).
				OnDragOver(func(_ taskDragID, over bool) {
					a.setDropTarget(t.ID, over)
				}).
				OnDrop(func(src taskDragID, _ ui.Point) {
					a.clearDrag()
					a.moveTaskParent(int64(src), t.ID)
				}).
				Children(func() {
					done := ui.NewSignal(t.Completed)
					ui.Checkbox(done, "").Label("切换完成状态：" + t.Title).OnChange(func() {
						a.setCompleted(t.ID, done.Get(), func() { done.Set(t.Completed) })
					})
					ui.Column().Style(s.Grow(1), s.Gap(2)).Children(func() {
						ui.Text(t.Title).
							Label("任务标题").
							Style(s.Width(s.Fill), s.NoWrap(true), s.MaxLines(1),
								s.When(func() bool { return t.Completed },
									s.Strikethrough(true), s.TextColor(s.Palette.TextMuted)))
						if t.Notes != "" {
							ui.Text(t.Notes).
								Style(noteText)
						}
						if t.DueOn != "" || t.Priority != "" || t.SubtaskTotal > 0 {
							ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
								if t.DueOn != "" {
									ui.Text(dueText(t.DueOn, today)).Style(dueStyle(t.DueOn, today))
								}
								if t.Priority != "" {
									ui.Text(priorityText(t.Priority)).Style(priorityStyle(t.Priority))
								}
								if t.SubtaskTotal > 0 {
									ui.Text(fmt.Sprintf("子任务 %d/%d", t.SubtaskDone, t.SubtaskTotal)).
										Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
								}
							})
						}
						if len(t.Tags) > 0 {
							ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
								for _, tag := range t.Tags {
									ui.Text("#" + tag).
										Label("按标签筛选：" + tag).
										Style(tagChip).
										OnClick(func() { a.tagFilter.Set(tag) })
								}
							})
						}
						if t.ListName != "" {
							ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Text("清单 · " + t.ListName).
									Label("查看清单：" + t.ListName).
									Style(listChip).
									OnClick(func() { a.listFilter.Set(t.ListName) })
							})
						}
					})
					ui.Row().Style(s.Gap(2), s.NoShrink(true), s.Align(s.Center)).Children(func() {
						if it.Depth == 0 {
							ui.Button("子任务").
								Style(editAction).
								Label("添加子任务：" + t.Title).
								OnClick(func() {
									if a.addingSub.Peek() == t.ID {
										a.addingSub.Set(-1)
									} else {
										a.addingSub.Set(t.ID)
									}
									a.subDraft.Set("")
									a.subError.Set("")
								})
						}
						ui.Button("编辑").
							Style(editAction).
							Label("编辑任务：" + t.Title).
							OnClick(func() { a.startEdit(t) })
						ui.Button("删除").
							Style(deleteAction).
							Label("删除任务：" + t.Title).
							OnClick(func() {
								a.deleteID.Set(t.ID)
								a.askDelete.Set(false)
								a.askDelete.Set(true)
							})
					})
				})
			ui.Show(func() bool { return a.addingSub.Get() == t.ID }, func() {
				a.subtaskForm(t)
			})
		})
	})
}

// subtaskForm 渲染父任务行下的子任务输入区。
func (a *app) subtaskForm(parent Task) {
	cancel := func() {
		a.addingSub.Set(-1)
		a.subError.Set("")
	}
	submit := func() { a.addSubtask(parent.ID, parent.ListID) }
	ui.Column().Style(subtaskFormStyle).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.TextInput(a.subDraft).
				Placeholder("子任务标题").
				OnSubmit(submit).
				OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEscape {
						cancel()
						return true
					}
					return false
				}).
				Label("子任务标题").
				Style(s.Grow(1), s.MinHeight(32))
			ui.PrimaryButton("添加子任务").OnClick(submit)
			ui.Button("取消").Style(footerButton).OnClick(cancel)
		})
		ui.Show(func() bool { return a.subError.Get() != "" }, func() {
			ui.Text(func() string { return a.subError.Get() }).Style(dangerText)
		})
	})
}

// ------------------------------ 交互逻辑 ------------------------------

// addTask 新增任务：校验 → 入库 → 清空输入并刷新。
func (a *app) addTask() {
	in := TaskInput{
		Title:    a.draft.Get(),
		DueOn:    signalDue(a.addDueAt, a.addDueSet),
		Priority: priorityValue(a.addPriority.Peek()),
		Notes:    a.addNotes.Get(),
		Tags:     a.addTags.Peek(),
		ListID:   a.assignListID(a.addList.Peek()),
	}
	task, err := a.store.AddTask(context.Background(), in)
	if err != nil {
		a.addError.Set(err.Error())
		return
	}
	a.addError.Set("")
	a.draft.Set("")
	a.addNotes.Set("")
	a.addPriority.Set(priorityLabels[0])
	a.addDueSet.Set(false)
	a.addTags.Set(nil)
	// 与 Web 版一致：停留在「已完成」筛选时切回「全部」，以便看到新任务。
	if filters[a.filter.Peek()] == FilterCompleted {
		a.filter.Set(0)
	}
	// 新增任务不在今日范围（截止日期在未来）时切到所有日期，避免“添加了却看不到”。
	if a.scope.Peek() == 0 && task.DueOn > todayKey() {
		a.scope.Set(1)
	}
	a.reload()
}

// addSubtask 在父任务下新增子任务，继承父任务的清单。
func (a *app) addSubtask(parentID, listID int64) {
	_, err := a.store.AddTask(context.Background(), TaskInput{
		Title:    a.subDraft.Get(),
		ListID:   listID,
		ParentID: parentID,
	})
	if err != nil {
		a.subError.Set(err.Error())
		return
	}
	a.subDraft.Set("")
	a.subError.Set("")
	if filters[a.filter.Peek()] == FilterCompleted {
		a.filter.Set(0)
	}
	a.reload()
}

// clearDrag 结束拖拽并复位所有拖拽高亮状态。
func (a *app) clearDrag() {
	if a.dragging.Peek() != -1 {
		a.dragging.Set(-1)
	}
	if a.dropTarget.Peek() != -1 {
		a.dropTarget.Set(-1)
	}
	if a.dropMain.Peek() {
		a.dropMain.Set(false)
	}
}

// setDropTarget 记录悬停的任务行，用于高亮落点。
func (a *app) setDropTarget(id int64, over bool) {
	if over {
		if a.dropTarget.Peek() != id {
			a.dropTarget.Set(id)
		}
	} else if a.dropTarget.Peek() == id {
		a.dropTarget.Set(-1)
	}
}

// moveTaskParent 把任务拖到目标父任务下（parentID 为 0 表示设为顶层任务）。
func (a *app) moveTaskParent(id, parentID int64) {
	if id == parentID {
		return
	}
	task, _, ok := a.findTask(id)
	if !ok || task.ParentID == parentID {
		return
	}
	if _, err := a.store.SetParent(context.Background(), id, parentID); err != nil {
		a.toastErr(err)
		return
	}
	a.reload()
	if parentID == 0 {
		a.toast("已设为主任务")
	} else {
		a.toast("已设为子任务")
	}
}

// startEdit 进入行内编辑，预填全部字段。
func (a *app) startEdit(t Task) {
	a.editError.Set("")
	a.editDraft.Set(t.Title)
	a.editNotes.Set(t.Notes)
	a.editPriority.Set(priorityLabel(t.Priority))
	a.editTags.Set(slices.Clone(t.Tags))
	if t.ListID != 0 {
		if name := a.listNameByID(t.ListID); name != "" {
			a.editList.Set(name)
		} else {
			a.editList.Set(ListInboxName)
		}
	} else {
		a.editList.Set(ListInboxName)
	}
	if at, ok := parseDay(t.DueOn); ok {
		a.editDueAt.Set(at)
		a.editDueSet.Set(true)
	} else {
		a.editDueSet.Set(false)
	}
	a.editing.Set(t.ID)
}

// saveEdit 保存行内编辑：校验 → 入库 → 退出编辑并刷新。
func (a *app) saveEdit(id int64) {
	in := TaskInput{
		Title:    a.editDraft.Get(),
		DueOn:    signalDue(a.editDueAt, a.editDueSet),
		Priority: priorityValue(a.editPriority.Peek()),
		Notes:    a.editNotes.Get(),
		Tags:     a.editTags.Peek(),
		ListID:   a.assignListID(a.editList.Peek()),
	}
	if _, err := a.store.UpdateTask(context.Background(), id, in); err != nil {
		a.editError.Set(err.Error())
		return
	}
	a.editError.Set("")
	a.editing.Set(-1)
	a.toast("任务已更新")
	a.reload()
}

// setCompleted 切换完成状态；失败时回滚勾选框。
func (a *app) setCompleted(id int64, completed bool, revert func()) {
	if _, err := a.store.SetCompleted(context.Background(), id, completed); err != nil {
		if revert != nil {
			revert()
		}
		a.toastErr(err)
		return
	}
	a.reload()
}

// confirmDelete 删除任务，并给出带撤销的提示。
func (a *app) confirmDelete() {
	a.askDelete.Set(false)
	id := a.deleteID.Get()
	if a.editing.Get() == id {
		a.editing.Set(-1)
	}
	removed := a.taskSubtree(id)
	root, _, ok := a.findTask(id)
	if err := a.store.Remove(context.Background(), id); err != nil {
		a.toastErr(err)
		return
	}
	a.reload()
	if !ok || a.ctx == nil {
		a.toast("任务已删除")
		return
	}
	msg := fmt.Sprintf("已删除「%s」", root.Title)
	if len(removed) > 1 {
		msg = fmt.Sprintf("已删除「%s」及 %d 个子任务", root.Title, len(removed)-1)
	}
	a.ctx.ToastAction(msg, "撤销", func() {
		for _, t := range sortParentFirst(removed) {
			if _, err := a.store.Restore(context.Background(), t); err != nil {
				a.toastErr(err)
				return
			}
		}
		a.reload()
		a.toast("已恢复任务")
	})
}

// confirmClear 清除所有已完成任务，并支持撤销。
func (a *app) confirmClear() {
	a.askClear.Set(false)
	var removed []Task
	for _, t := range a.all.Peek() {
		if t.Completed {
			removed = append(removed, t)
		}
	}
	n, err := a.store.ClearCompleted(context.Background())
	if err != nil {
		a.toastErr(err)
		return
	}
	if a.editing.Get() >= 0 {
		if task, _, ok := a.findTask(a.editing.Get()); ok && task.Completed {
			a.editing.Set(-1)
		}
	}
	a.reload()
	if a.ctx == nil || len(removed) == 0 {
		a.toast(fmt.Sprintf("已清除 %d 项已完成任务", n))
		return
	}
	a.ctx.ToastAction(fmt.Sprintf("已清除 %d 项已完成任务", n), "撤销", func() {
		for _, t := range sortParentFirst(removed) {
			if _, err := a.store.Restore(context.Background(), t); err != nil {
				a.toastErr(err)
				return
			}
		}
		a.reload()
		a.toast("已恢复已完成任务")
	})
}

// ------------------------------ 辅助 ------------------------------

// findTask 按 ID 查找当前任务。
func (a *app) findTask(id int64) (Task, int, bool) {
	for i, t := range a.all.Peek() {
		if t.ID == id {
			return t, i, true
		}
	}
	return Task{}, -1, false
}

// taskTitle 返回待删任务的标题（弹窗文案用）。
func (a *app) taskTitle(id int64) string {
	if t, _, ok := a.findTask(id); ok {
		return t.Title
	}
	return ""
}

// emptyText 按范围、筛选与搜索返回空态文案。
func (a *app) emptyText() string {
	if strings.TrimSpace(a.search.Peek()) != "" {
		return "没有匹配的任务"
	}
	if a.tagFilter.Peek() != "" {
		return "没有带该标签的任务"
	}
	if name := a.listFilter.Peek(); name != ListAllName && name != ListInboxName {
		return "该清单暂无任务"
	}
	if a.scope.Peek() == 0 {
		switch filters[a.filter.Peek()] {
		case FilterActive:
			return "今日没有未完成任务"
		case FilterCompleted:
			return "今日没有已完成任务"
		default:
			return "今日暂无任务"
		}
	}
	switch filters[a.filter.Peek()] {
	case FilterActive:
		return "暂无未完成任务"
	case FilterCompleted:
		return "暂无已完成任务"
	default:
		return "暂无待办事项"
	}
}

// emptyHint 按范围、筛选与搜索返回空态提示语。
func (a *app) emptyHint() string {
	if strings.TrimSpace(a.search.Peek()) != "" {
		return "换个关键词，或清空搜索框"
	}
	if a.tagFilter.Peek() != "" {
		return "点击上方「清除筛选」查看全部任务"
	}
	if name := a.listFilter.Peek(); name != ListAllName && name != ListInboxName {
		return "在上方添加任务，或切换到「全部清单」"
	}
	if a.scope.Peek() == 0 {
		switch filters[a.filter.Peek()] {
		case FilterActive:
			return "所有任务都已完成，休息一下吧"
		case FilterCompleted:
			return "完成的任务会出现在这里"
		default:
			return "在上方输入框添加任务，或查看所有日期"
		}
	}
	switch filters[a.filter.Peek()] {
	case FilterActive:
		return "所有任务都已完成，休息一下吧"
	case FilterCompleted:
		return "完成的任务会出现在这里"
	default:
		return "在上方输入框添加你的第一项任务"
	}
}

// taskSubtree 返回以 id 为根的任务及其全部后代（父在前）。
func (a *app) taskSubtree(id int64) []Task {
	all := a.all.Peek()
	children := make(map[int64][]Task)
	var root Task
	found := false
	for _, t := range all {
		if t.ID == id {
			root, found = t, true
		}
		if t.ParentID != 0 {
			children[t.ParentID] = append(children[t.ParentID], t)
		}
	}
	if !found {
		return nil
	}
	var out []Task
	seen := map[int64]bool{}
	var walk func(Task)
	walk = func(t Task) {
		if seen[t.ID] {
			return
		}
		seen[t.ID] = true
		out = append(out, t)
		for _, c := range children[t.ID] {
			walk(c)
		}
	}
	walk(root)
	return out
}

// sortParentFirst 按父子层级排序，保证恢复时父任务先于子任务入库。
func sortParentFirst(tasks []Task) []Task {
	byID := make(map[int64]Task, len(tasks))
	for _, t := range tasks {
		byID[t.ID] = t
	}
	depth := func(t Task) int {
		d, seen := 0, map[int64]bool{}
		for t.ParentID != 0 {
			if seen[t.ID] {
				break
			}
			seen[t.ID] = true
			p, ok := byID[t.ParentID]
			if !ok {
				break
			}
			t = p
			d++
		}
		return d
	}
	out := slices.Clone(tasks)
	slices.SortStableFunc(out, func(x, y Task) int { return depth(x) - depth(y) })
	return out
}

// applyTheme 把主题选项应用到当前窗口；idx 越界时按跟随系统处理。
func (a *app) applyTheme(idx int) {
	if a.ctx == nil {
		return
	}
	if idx < 0 || idx >= len(themeValues) {
		a.ctx.SetTheme(nil)
		return
	}
	switch themeValues[idx] {
	case "light":
		a.ctx.SetTheme(ui.LightTheme())
	case "dark":
		a.ctx.SetTheme(ui.DarkTheme())
	default:
		a.ctx.SetTheme(nil) // 跟随系统外观。
	}
}

// themeIndex 把持久化的主题值转成选项索引。
func themeIndex(value string) int {
	for i, v := range themeValues {
		if v == value {
			return i
		}
	}
	return len(themeValues) - 1 // 默认跟随系统。
}

// settingString 读取字符串设置；未设置或读取失败时返回 def。
func settingString(store *TaskStore, key, def string) string {
	v, err := store.Setting(context.Background(), key)
	if err != nil || v == "" {
		return def
	}
	return v
}

// saveStringSetting 持久化字符串设置；失败时提示。
func (a *app) saveStringSetting(key, value string) {
	if err := a.store.SetSetting(context.Background(), key, value); err != nil {
		a.toastErr(err)
	}
}

// settingBool 读取布尔设置；未设置或读取失败时返回 def。
func settingBool(store *TaskStore, key string, def bool) bool {
	v, err := store.Setting(context.Background(), key)
	if err != nil || v == "" {
		return def
	}
	return v == "1"
}

// saveBoolSetting 持久化布尔设置；失败时提示但不回滚开关。
func (a *app) saveBoolSetting(key string, on bool) {
	v := "0"
	if on {
		v = "1"
	}
	if err := a.store.SetSetting(context.Background(), key, v); err != nil {
		a.toastErr(err)
	}
}

// toast 显示一条轻提示（与 Web 版 toast 对应）。
func (a *app) toast(msg string) {
	if a.ctx != nil {
		a.ctx.Toast(msg)
	}
}

// toastErr 显示错误提示；ErrNotFound 转为更友好的文案。
func (a *app) toastErr(err error) {
	msg := err.Error()
	if strings.Contains(msg, "任务不存在") {
		a.toast("任务不存在，可能已被删除")
		return
	}
	a.toast("操作失败：" + msg)
}

// signalDue 把日期信号（含是否设置）转成存储用的 YYYY-MM-DD 或空串。
func signalDue(at *ui.Signal[time.Time], set *ui.Signal[bool]) string {
	if !set.Peek() {
		return ""
	}
	return at.Peek().Format("2006-01-02")
}

// parseDay 解析 YYYY-MM-DD 为本地时间。
func parseDay(day string) (time.Time, bool) {
	if day == "" {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("2006-01-02", day, time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// priorityLabel 把存储值转成下拉框显示值。
func priorityLabel(p string) string {
	switch p {
	case PriorityHigh:
		return "高"
	case PriorityMedium:
		return "中"
	case PriorityLow:
		return "低"
	default:
		return "无"
	}
}

// priorityValue 把下拉框显示值转成存储值。
func priorityValue(label string) string {
	switch label {
	case "高":
		return PriorityHigh
	case "中":
		return PriorityMedium
	case "低":
		return PriorityLow
	default:
		return ""
	}
}

// priorityText 返回优先级文案。
func priorityText(p string) string {
	switch p {
	case PriorityHigh:
		return "高优先级"
	case PriorityMedium:
		return "中优先级"
	case PriorityLow:
		return "低优先级"
	default:
		return ""
	}
}

// dueText 返回行内截止日期文案：逾期 / 今天截止 / 日期。
func dueText(due, today string) string {
	at, ok := parseDay(due)
	if !ok {
		return due
	}
	label := fmt.Sprintf("%d月%d日", int(at.Month()), at.Day())
	switch dueBucket(due, today) {
	case 0:
		return "逾期 " + label
	case 1:
		return "今天截止"
	default:
		return label
	}
}

// dueStyle 返回截止日期文案的样式：逾期红色，今天强调色，其余弱化。
func dueStyle(due, today string) s.Attr {
	switch dueBucket(due, today) {
	case 0:
		return s.Of(s.FontSize(11), s.TextColor(s.Palette.Danger))
	case 1:
		return s.Of(s.FontSize(11), s.TextColor(s.Palette.Accent), s.FontWeight(s.Bold))
	default:
		return s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	}
}

// priorityStyle 返回优先级文案的样式。
func priorityStyle(p string) s.Attr {
	switch p {
	case PriorityHigh:
		return s.Of(s.FontSize(11), s.TextColor(s.Palette.Danger))
	case PriorityMedium:
		return s.Of(s.FontSize(11), s.TextColor(s.Palette.Accent))
	default:
		return s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	}
}

// todayText 返回「12月9日 星期三」式日期文案。
func todayText() string {
	n := time.Now()
	weekdays := []string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}
	return fmt.Sprintf("%d月%d日 %s", int(n.Month()), n.Day(), weekdays[n.Weekday()])
}

// ------------------------------ 样式 ------------------------------

var (
	page       = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20), s.Gap(12))
	titleStyle = s.Of(s.FontSize(26), s.FontWeight(s.Bold))
	muted      = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	dangerText = s.Of(s.FontSize(12), s.TextColor(s.Palette.Danger), s.PaddingLeft(2))

	addButton    = s.Of(s.MinHeight(36), s.Padding(7, 18))
	footerButton = s.Of(s.Padding(5, 12), s.FontSize(12))
	headerButton = s.Of(s.Padding(5, 12), s.FontSize(12))
	settingHint  = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.PaddingLeft(2))
	dateButton   = s.Of(s.Padding(5, 10), s.MinHeight(32), s.MinWidth(112), s.FontSize(12))
	pickerButton = s.Of(s.Padding(4, 12), s.FontSize(12))

	// 列表卡片：圆角边框包住滚动列表，避免行内容直接贴在页面背景上。
	listCard = s.Of(
		s.Grow(1), s.Background(s.Palette.Surface), s.BorderWidth(1),
		s.BorderColor(s.Palette.Border), s.Radius(10), s.Overflow(s.Clip),
	)
	// 主任务落点：拖到此处把任务提升为顶层任务。
	mainDropZone = s.Of(
		s.Width(s.Fill), s.Padding(6, 12), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(8),
	)
	mainDropText = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))

	// 空态在卡片内垂直居中，标题与提示分两级。
	emptyWrap      = s.Of(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.Padding(24))
	emptyTitle     = s.Of(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
	emptyHintStyle = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Opacity(0.75))

	// 分组标题：吸顶时用不透明背景盖住下面的行。
	sectionRow = s.Of(
		s.Width(s.Fill), s.Padding(6, 14), s.Background(s.Palette.Surface),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border),
	)
	sectionText = s.Of(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))

	// 任务行：整行可悬停，底部细分隔线；标题占据剩余宽度。
	taskRowStyle = s.Of(
		s.Width(s.Fill), s.Padding(10, 14), s.Gap(12), s.Align(s.Center),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	editRow = s.Of(
		s.Width(s.Fill), s.Padding(10, 14), s.Gap(6),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border),
	)
	subtaskFormStyle = s.Of(
		s.Width(s.Fill), s.Padding(8, 14, 8, 34), s.Gap(6),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border),
	)
	noteText = s.Of(
		s.FontSize(12), s.TextColor(s.Palette.TextMuted),
		s.NoWrap(true), s.MaxLines(1),
	)
	tagChip = s.Of(
		s.FontSize(11), s.TextColor(s.Palette.Accent),
		s.Padding(1, 4), s.Radius(4), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	listChip = s.Of(
		s.FontSize(11), s.TextColor(s.Palette.TextMuted),
		s.Padding(1, 4), s.Radius(4), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	tagFilterRow  = s.Of(s.Width(s.Fill), s.Padding(4, 10), s.Background(s.Palette.Surface), s.Radius(6))
	tagFilterText = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))

	// 行内操作做成紧凑的幽灵按钮，避免抢过任务标题的视觉重心。
	ghostButton = s.Of(
		s.Padding(4, 10), s.Radius(6), s.Background(s.Transparent),
		s.BorderWidth(0), s.FontSize(12), s.TextColor(s.Palette.TextMuted),
		s.NoShrink(true),
	)
	editAction = s.Of(ghostButton,
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
	deleteAction = s.Of(ghostButton,
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Danger)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
)
