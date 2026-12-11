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

// 分组标题。
const (
	headerOverdue = "逾期"
	headerToday   = "今天"
	headerLater   = "之后"
	headerNone    = "无日期"
)

// listItem 是列表中的一行：任务，或分组标题（Header 非空）。
type listItem struct {
	Task   Task
	Header string
}

// listOptions 决定任务如何筛选、搜索、排序与分组。
type listOptions struct {
	Filter   Filter
	Search   string
	Tag      string // 只显示带此标签的任务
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
}

// 设置项键名与默认值。
const (
	settingCloseToTray    = "close_to_tray"
	settingMinimizeToTray = "minimize_to_tray"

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
	}
	if tags, err := store.Tags(context.Background()); err == nil {
		a.knownTags.Set(tags)
	}
	a.shown = ui.NewMemoFunc(func() []listItem {
		return buildList(a.all.Get(), listOptions{
			Filter:   filters[a.filter.Get()],
			Search:   a.search.Get(),
			Tag:      a.tagFilter.Get(),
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
		if a.Header != b.Header ||
			a.Task.ID != b.Task.ID ||
			a.Task.Title != b.Task.Title ||
			a.Task.Completed != b.Task.Completed ||
			a.Task.DueOn != b.Task.DueOn ||
			a.Task.Priority != b.Task.Priority ||
			a.Task.Notes != b.Task.Notes ||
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
func buildList(tasks []Task, o listOptions) []listItem {
	var kept []Task
	q := strings.ToLower(strings.TrimSpace(o.Search))
	for _, t := range tasks {
		if o.Filter == FilterActive && t.Completed {
			continue
		}
		if o.Filter == FilterCompleted && !t.Completed {
			continue
		}
		if o.Tag != "" && !slices.Contains(t.Tags, o.Tag) {
			continue
		}
		if q != "" && !matchesTask(t, q) {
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
		for _, t := range group {
			out = append(out, listItem{Task: t})
		}
	}
	return out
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
}

// view 组装主窗口界面，运行一次。
func (a *app) view() {
	a.ctx = ui.Current()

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
			ui.Button("设置").
				Style(headerButton).
				OnClick(func() { a.askSettings.Set(true) })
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
	// 设置：窗口关闭 / 最小化时是否隐藏到托盘。
	ui.Dialog(a.askSettings, func(panel ui.Element) {
		ui.Text("设置").Style(s.FontSize(18), s.FontWeight(s.Bold))
		ui.Text("窗口与托盘").Style(muted)
		ui.Divider()
		ui.Column().Style(s.Gap(16)).Children(func() {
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

// addForm 渲染新增区：标题、可选日期/优先级/备注与校验提示。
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
			duePicker(a.addDueAt, a.addDueSet, "截止日期")
			ui.Select(a.addPriority, priorityLabels).
				Label("优先级").
				Style(s.MinWidth(92), s.MaxHeight(32))
			ui.TextInput(a.addNotes).
				Placeholder("备注（可选）").
				Label("备注").
				Style(s.Grow(1), s.MinHeight(32))
		})
		ui.TokenField(a.addTags, a.knownTags).
			Placeholder("标签（回车添加，可留空）").
			Label("标签").
			Style(s.MinHeight(32))
		ui.Show(func() bool { return a.addError.Get() != "" }, func() {
			ui.Text(func() string { return a.addError.Get() }).Style(dangerText)
		})
	})
}

// toolbar 渲染搜索框与排序切换。
func (a *app) toolbar() {
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.SearchField(a.search).
			Placeholder("搜索任务标题").
			Label("搜索任务").
			Style(s.Grow(1), s.MinHeight(32))
		ui.Select(a.sortMode, sortLabels).
			Label("排序").
			Style(s.MinWidth(120), s.MaxHeight(32))
	})
}

// listArea 渲染筛选行与任务列表卡片。
func (a *app) listArea() {
	// 日期范围与状态筛选同一行，节省纵向空间。
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Segmented(a.scope, scopes...).
			Label("日期范围").
			Style(s.NoShrink(true))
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

// footer 渲染底部统计与清除操作。
func (a *app) footer() {
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Textf("还有 %d 项未完成", a.active).Style(muted)
		ui.Spacer()
		ui.Button("清除已完成").
			Style(footerButton).
			Disabled(func() bool { return a.completed.Get() == 0 }).
			OnClick(func() { a.askClear.Set(false); a.askClear.Set(true) })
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
		// 普通行：勾选框 + 标题/备注/元信息 + 行内操作。
		ui.Row().Style(taskRowStyle).Children(func() {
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
				if t.DueOn != "" || t.Priority != "" {
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						if t.DueOn != "" {
							ui.Text(dueText(t.DueOn, today)).Style(dueStyle(t.DueOn, today))
						}
						if t.Priority != "" {
							ui.Text(priorityText(t.Priority)).Style(priorityStyle(t.Priority))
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
			})
			ui.Row().Style(s.Gap(2), s.NoShrink(true), s.Align(s.Center)).Children(func() {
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

// startEdit 进入行内编辑，预填全部字段。
func (a *app) startEdit(t Task) {
	a.editError.Set("")
	a.editDraft.Set(t.Title)
	a.editNotes.Set(t.Notes)
	a.editPriority.Set(priorityLabel(t.Priority))
	a.editTags.Set(slices.Clone(t.Tags))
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
	removed, _, ok := a.findTask(id)
	if err := a.store.Remove(context.Background(), id); err != nil {
		a.toastErr(err)
		return
	}
	a.reload()
	if !ok || a.ctx == nil {
		a.toast("任务已删除")
		return
	}
	a.ctx.ToastAction(fmt.Sprintf("已删除「%s」", removed.Title), "撤销", func() {
		if _, err := a.store.Restore(context.Background(), removed); err != nil {
			a.toastErr(err)
			return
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
		for _, t := range removed {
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
	noteText = s.Of(
		s.FontSize(12), s.TextColor(s.Palette.TextMuted),
		s.NoWrap(true), s.MaxLines(1),
	)
	tagChip = s.Of(
		s.FontSize(11), s.TextColor(s.Palette.Accent),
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
