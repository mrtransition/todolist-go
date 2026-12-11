// 我的待办（简单 Todolist）桌面应用——mygo 原生 UI 重构版。
//
// 以单一 Go 二进制替代 .NET Framework + WebView2 桌面版：
//   - 界面由 mygo ui 包在 GPU 上直接绘制，无 WebView、无 HTML/JS；
//   - 数据层为 mygo 官方 SQLite 插件（无 cgo），tasks 表在 Node Web 版 /
//     .NET 桌面版五列基础上可空追加三列，旧客户端仍可读写，数据库默认仍位于
//     %APPDATA%\SimpleTodolist\data\todolist.db，现有数据无缝继承；
//   - 功能对齐《简单 Todolist 需求规格说明书》FR-01～FR-09。
//
// 构建（Windows x64）：$env:GOARCH='amd64'; go tool mygo build
//
// v2 起：启动自动备份轮转、删除撤销、标题搜索与创建/更新时间排序、
// 今日/所有日期视图，以及截止日期、优先级、备注三个可空列。
package main

import (
	"context"
	"log"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// backupKeep 是启动备份保留的快照份数。
const backupKeep = 10

func main() {
	app := mygo.App
	app.SetName("SimpleTodolist") // 决定用户数据目录与窗口状态存储。
	app.SetVersion("2.2.0")

	// 单实例：重复启动时唤起已有窗口后退出。
	if !app.RequestSingleInstanceLock() {
		return
	}

	ctx := context.Background()
	store, err := openDefaultStore(ctx)
	if err != nil {
		log.Fatal(err)
	}

	// 启动时自动做一次轮转快照：单文件数据库损坏时仍有可回退的副本。
	if path, err := store.RotateBackup(ctx, backupKeep); err != nil {
		log.Printf("启动备份失败: %v", err)
	} else {
		log.Printf("已创建启动备份: %s", path)
	}

	a := newApp(store)
	if list, err := store.List(ctx, FilterAll); err == nil {
		a.all.Set(list) // 预载入：视图运行前写入信号。
	}

	app.OnSecondInstance(func([]string, string) {
		a.showWindow()
	})

	// 退出流程开始后，关闭窗口不再拦截到托盘。
	app.OnBeforeQuit(func(*mygo.QuitEvent) {
		a.quitting = true
	})
	app.OnQuitCanceled(func() {
		a.quitting = false
	})

	app.WhenReady(func() {
		app.SetMenu(a.menu())
		a.openWindow()
		a.setupTray()
	})

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
	store.Close()
}

// openWindow 创建主窗口。
func (a *app) openWindow() {
	a.win = mygo.NewWindow(mygo.WindowOptions{
		Title:     "我的待办",
		Width:     480,
		Height:    640,
		MinWidth:  360,
		MinHeight: 480,
		StateKey:  "main", // 记住上次位置与大小。
		Content:   ui.View(a.view),
	})
	// 关闭窗口：按设置隐藏到托盘，而不是退出。
	a.win.OnClose(func(e *mygo.CloseEvent) {
		if a.quitting || !a.closeToTray.Peek() {
			return
		}
		e.PreventDefault()
		a.win.Hide()
	})
	// 最小化窗口：按设置从任务栏隐藏，只保留托盘图标。
	a.win.OnMinimize(func() {
		if a.minimizeToTray.Peek() {
			a.win.Hide()
		}
	})
}

// menu 应用菜单：文件（备份、打开数据目录、退出）、编辑、查看、窗口。
func (a *app) menu() *mygo.Menu {
	return mygo.NewMenu([]*mygo.MenuItem{
		{Label: "文件", Submenu: []*mygo.MenuItem{
			{Label: "设置…", Accelerator: "CmdOrCtrl+,", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				a.askSettings.Set(true)
			}},
			mygo.Separator(),
			{Label: "备份数据…", Accelerator: "CmdOrCtrl+B", Click: func(_ *mygo.MenuItem, w *mygo.Window) {
				go a.backup(w) // 对话框阻塞，放到 goroutine。
			}},
			{Label: "打开数据目录", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				openDataDir(a.store.Path())
			}},
			mygo.Separator(),
			{Label: "隐藏到托盘", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				a.win.Hide()
			}},
			{Role: mygo.RoleQuit},
		}},
		{Role: mygo.RoleEditMenu},
		{Role: mygo.RoleViewMenu},
		{Role: mygo.RoleWindowMenu},
	})
}

// backup 备份数据库到用户选择的路径。
func (a *app) backup(parent *mygo.Window) {
	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Parent:      parent,
		Title:       "备份数据",
		DefaultPath: "todolist-backup.db",
		Filters:     []mygo.FileFilter{{Name: "SQLite 数据库", Extensions: []string{"db"}}},
	})
	if err != nil || path == "" {
		return // 取消或失败即返回。
	}
	msg := "备份完成：" + path
	if err := a.store.Backup(context.Background(), path); err != nil {
		a.win.Update(func() { a.toastErr(err) })
		return
	}
	a.win.Update(func() { a.toast(msg) })
}

// openDataDir 用系统文件管理器打开数据库所在目录。
func openDataDir(dbPath string) {
	dir := filepath.Dir(dbPath)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer.exe", dir)
	case "darwin":
		cmd = exec.Command("open", dir)
	default:
		cmd = exec.Command("xdg-open", dir)
	}
	_ = cmd.Start()
}
