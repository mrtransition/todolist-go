// 原生 UI 视图层：与 Web 版前端同构的功能区——标题、输入、筛选、
// 任务列表、底部统计与清除、删除确认弹窗。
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

// app 是窗口的状态，全部为信号；视图运行一次，之后只随信号更新。
type app struct {
	store *TaskStore
	win   *mygo.Window
	ctx   *ui.Context // 窗口服务（Toast 等），视图运行时取得

	all       *ui.Signal[[]Task] // 全量任务，写操作后整体刷新
	shown     *ui.Memo[[]Task]   // 按当前筛选派生的展示列表
	active    *ui.Memo[int]      // 未完成数量
	completed *ui.Memo[int]      // 已完成数量

	filter    *ui.Signal[int]    // 筛选段索引
	draft     *ui.Signal[string] // 新任务输入
	addError  *ui.Signal[string] // 新增校验错误
	editing   *ui.Signal[int64]  // 正在编辑的任务 ID（-1 表示无）
	editDraft *ui.Signal[string] // 编辑中的标题
	editError *ui.Signal[string] // 编辑校验错误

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
	a := &app{
		store:          store,
		all:            ui.NewSignalFunc([]Task(nil), nil),
		filter:         ui.NewSignal(0),
		draft:          ui.NewSignal(""),
		addError:       ui.NewSignal(""),
		editing:        ui.NewSignal[int64](-1),
		editDraft:      ui.NewSignal(""),
		editError:      ui.NewSignal(""),
		askDelete:      ui.NewSignal(false),
		deleteID:       ui.NewSignal[int64](-1),
		askClear:       ui.NewSignal(false),
		askSettings:    ui.NewSignal(false),
		closeToTray:    ui.NewSignal(settingBool(store, settingCloseToTray, defaultCloseToTray)),
		minimizeToTray: ui.NewSignal(settingBool(store, settingMinimizeToTray, defaultMinimizeToTray)),
	}
	a.shown = ui.NewMemoFunc(func() []Task {
		f := filters[a.filter.Get()]
		var out []Task
		for _, t := range a.all.Get() {
			if f == FilterAll || (f == FilterCompleted) == t.Completed {
				out = append(out, t)
			}
		}
		return out
	}, func(x, y []Task) bool { return slices.Equal(x, y) })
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
	return a
}

func intEqual(a, b int) bool { return a == b }

// reload 从数据库重新载入全量任务并更新信号。
func (a *app) reload() {
	list, err := a.store.List(context.Background(), FilterAll)
	if err != nil {
		a.toastErr(err)
		return
	}
	a.all.Set(list)
}

// view 组装主窗口界面，运行一次。
func (a *app) view() {
	a.ctx = ui.Current()

	ui.Column().Style(page).Children(func() {
		// 标题区：标题与日期紧凑成一组，右侧是设置入口。
		ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Gap(2)).Children(func() {
				ui.Text("我的待办").Style(titleStyle)
				ui.Text(todayText()).Style(muted)
			})
			ui.Button("设置").
				Style(headerButton).
				OnClick(func() { a.askSettings.Set(true) })
		})

		// 输入区：输入框 + 添加按钮，错误提示紧贴输入框。
		ui.Column().Style(s.Gap(6)).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.TextInput(a.draft).
					Placeholder("要做点什么？").
					OnSubmit(a.addTask).
					Label("新任务标题").
					Style(s.Grow(1), s.MinHeight(36))
				ui.PrimaryButton("添加").Style(addButton).OnClick(a.addTask)
			})
			ui.Show(func() bool { return a.addError.Get() != "" }, func() {
				ui.Text(func() string { return a.addError.Get() }).Style(dangerText)
			})
		})

		// 筛选区。
		ui.Segmented(a.filter, "全部", "未完成", "已完成").
			FillEqually().Label("任务筛选")

		// 列表区：卡片内互斥显示空态与虚拟化列表。
		ui.Column().Style(listCard).Children(func() {
			ui.Show(func() bool { return len(a.shown.Get()) == 0 }, func() {
				ui.Column().Style(emptyWrap).Children(func() {
					ui.Text(func() string { return a.emptyText() }).Style(emptyTitle)
					ui.Text(func() string { return a.emptyHint() }).Style(emptyHintStyle)
				})
			}, func() {
				ui.List(a.shown, func(t Task) int64 { return t.ID }, a.taskRow).
					RowLabel(func(t Task) string { return t.Title }).
					Style(s.Grow(1)).
					Label("任务列表")
			})
		})

		// 底部状态区：未完成统计靠左，清除操作靠右。
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Textf("还有 %d 项未完成", a.active).Style(muted)
			ui.Spacer()
			ui.Button("清除已完成").
				Style(footerButton).
				Disabled(func() bool { return a.completed.Get() == 0 }).
				OnClick(func() { a.askClear.Set(false); a.askClear.Set(true) })
		})
	})

	// 删除确认。
	ui.AlertDialog(a.askDelete,
		func() string { return "删除任务" },
		func() string {
			return fmt.Sprintf("确定删除「%s」吗？此操作不可恢复。", a.taskTitle(a.deleteID.Get()))
		},
		ui.AlertButton{Label: "取消", OnClick: func() { a.askDelete.Set(false) }},
		ui.AlertButton{Label: "删除", Destructive: true, OnClick: a.confirmDelete},
	)
	// 清除已完成确认。
	ui.AlertDialog(a.askClear,
		"清除已完成任务",
		"确定清除所有已完成任务吗？此操作不可恢复。",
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

// taskRow 渲染一行任务：勾选框、标题、编辑/删除按钮；编辑态换成编辑表单。
func (a *app) taskRow(t Task, _ ui.ListRow) {
	ui.Show(func() bool { return a.editing.Get() == t.ID }, func() {
		// 编辑行：输入框（Enter 保存、Esc 取消）+ 保存/取消。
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
			ui.Show(func() bool { return a.editError.Get() != "" }, func() {
				ui.Text(func() string { return a.editError.Get() }).Style(dangerText)
			})
		})
	}, func() {
		// 普通行：勾选框 + 标题 + 行内操作，横向排布。
		ui.Row().Style(taskRow).Children(func() {
			done := ui.NewSignal(t.Completed)
			ui.Checkbox(done, "").Label("切换完成状态：" + t.Title).OnChange(func() {
				a.setCompleted(t.ID, done.Get(), func() { done.Set(t.Completed) })
			})
			ui.Text(t.Title).
				Label("任务标题").
				Style(s.Grow(1), s.NoWrap(true), s.MaxLines(1),
					s.When(func() bool { return t.Completed },
						s.Strikethrough(true), s.TextColor(s.Palette.TextMuted)))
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
	title := a.draft.Get()
	trimmed, err := validateTitle(title)
	if err != nil {
		a.addError.Set(err.Error())
		return
	}
	a.addError.Set("")
	task, err := a.store.Add(context.Background(), trimmed)
	if err != nil {
		a.addError.Set(err.Error())
		return
	}
	a.draft.Set("")
	// 与 Web 版一致：停留在「已完成」筛选时切回「全部」，以便看到新任务。
	if filters[a.filter.Peek()] == FilterCompleted {
		a.filter.Set(0)
	}
	a.reload()
	_ = task
}

// startEdit 进入行内编辑。
func (a *app) startEdit(t Task) {
	a.editError.Set("")
	a.editDraft.Set(t.Title)
	a.editing.Set(t.ID)
}

// saveEdit 保存行内编辑：校验 → 入库 → 退出编辑并刷新。
func (a *app) saveEdit(id int64) {
	title := a.editDraft.Get()
	trimmed, err := validateTitle(title)
	if err != nil {
		a.editError.Set(err.Error())
		return
	}
	a.editError.Set("")
	if _, err := a.store.UpdateTitle(context.Background(), id, trimmed); err != nil {
		a.editError.Set(err.Error())
		return
	}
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

// confirmDelete 执行删除。
func (a *app) confirmDelete() {
	a.askDelete.Set(false)
	id := a.deleteID.Get()
	if a.editing.Get() == id {
		a.editing.Set(-1)
	}
	if err := a.store.Remove(context.Background(), id); err != nil {
		a.toastErr(err)
		return
	}
	a.toast("任务已删除")
	a.reload()
}

// confirmClear 清除所有已完成任务。
func (a *app) confirmClear() {
	a.askClear.Set(false)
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
	a.toast(fmt.Sprintf("已清除 %d 项已完成任务", n))
	a.reload()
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

// emptyText 按筛选返回空态文案。
func (a *app) emptyText() string {
	switch filters[a.filter.Get()] {
	case FilterActive:
		return "暂无未完成任务"
	case FilterCompleted:
		return "暂无已完成任务"
	default:
		return "暂无待办事项"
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

// emptyHint 按筛选返回空态提示语。
func (a *app) emptyHint() string {
	switch filters[a.filter.Get()] {
	case FilterActive:
		return "所有任务都已完成，休息一下吧"
	case FilterCompleted:
		return "完成的任务会出现在这里"
	default:
		return "在上方输入框添加你的第一项任务"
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

// todayText 返回「12月9日 星期三」式日期文案。
func todayText() string {
	n := time.Now()
	weekdays := []string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}
	return fmt.Sprintf("%d月%d日 %s", int(n.Month()), n.Day(), weekdays[n.Weekday()])
}

// ------------------------------ 样式 ------------------------------

var (
	page       = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20), s.Gap(14))
	titleStyle = s.Of(s.FontSize(26), s.FontWeight(s.Bold))
	muted      = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	dangerText = s.Of(s.FontSize(12), s.TextColor(s.Palette.Danger), s.PaddingLeft(2))

	addButton    = s.Of(s.MinHeight(36), s.Padding(7, 18))
	footerButton = s.Of(s.Padding(5, 12), s.FontSize(12))
	headerButton = s.Of(s.Padding(5, 12), s.FontSize(12))
	settingHint  = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.PaddingLeft(2))

	// 列表卡片：圆角边框包住滚动列表，避免行内容直接贴在页面背景上。
	listCard = s.Of(
		s.Grow(1), s.Background(s.Palette.Surface), s.BorderWidth(1),
		s.BorderColor(s.Palette.Border), s.Radius(10), s.Overflow(s.Clip),
	)

	// 空态在卡片内垂直居中，标题与提示分两级。
	emptyWrap      = s.Of(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.Padding(24))
	emptyTitle     = s.Of(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
	emptyHintStyle = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Opacity(0.75))

	// 任务行：整行可悬停，底部细分隔线；标题占据剩余宽度。
	taskRow = s.Of(
		s.Width(s.Fill), s.Padding(12, 14), s.Gap(12), s.Align(s.Center),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	editRow = s.Of(
		s.Width(s.Fill), s.Padding(10, 14), s.Gap(6),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border),
	)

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
