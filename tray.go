// 托盘图标与窗口隐藏/恢复：关闭或最小化到托盘后，仍可从通知区域唤醒。
package main

import (
	_ "embed"
	"log"

	"github.com/egoist/mygo"
)

//go:embed resources/tray.png
var trayIconPNG []byte

// setupTray 创建常驻托盘图标。须在应用就绪后调用。
func (a *app) setupTray() {
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:      "main",
		Icon:    trayIconPNG,
		ToolTip: "我的待办",
		Menu: mygo.NewMenu([]*mygo.MenuItem{
			{Label: "显示主窗口", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				a.showWindow()
			}},
			{Label: "设置…", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				a.showWindow()
				a.askSettings.Set(true)
			}},
			mygo.Separator(),
			{Label: "退出", Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				mygo.App.Quit()
			}},
		}),
	})
	if err != nil {
		log.Printf("创建托盘图标失败: %v", err)
		return
	}
	// Windows 的托盘单击/双击都上报为点击：直接恢复主窗口；
	// 右键仍由托盘菜单处理（macOS/Linux 上点击则打开菜单）。
	tray.OnClick(func() {
		a.showWindow()
	})
	a.tray = tray
}

// showWindow 从托盘恢复主窗口：先取消最小化，再显示并聚焦。
func (a *app) showWindow() {
	if a.win == nil || a.win.IsDestroyed() {
		return
	}
	if a.win.IsMinimized() {
		a.win.Restore()
	}
	a.win.Show()
	a.win.Focus()
}
