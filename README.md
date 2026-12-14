# 我的待办（简单 Todolist）· mygo 原生 UI 版

「简单 Todolist」桌面版的 **mygo 重构实现**：以单一 Go 二进制替代 .NET Framework 4.8 + WebView2 桌面版，界面由 [mygo](https://github.com/egoist/mygo) `ui` 包在 GPU 上直接绘制——**无 WebView、无 HTML/JS、无前端构建**，窗口即时打开、内存占用小。

- 数据层：mygo 官方 SQLite 插件（Zig 预编译原生模块，**无 cgo**）
- 界面：mygo 原生 UI（信号驱动，仅变化处重绘；任务列表虚拟化渲染）
- 数据：`tasks` 表沿用 Node Web 版 / .NET 桌面版的五列，并**可空追加** `due_on`、`priority`、`notes`、`list_id`；标签放在新增的 `tags` / `task_tags` 表中，清单放在 `lists` 表，均不改动共享表的既有列；数据库仍位于 `%APPDATA%\SimpleTodolist\data\todolist.db`，**现有数据无缝继承，旧客户端可继续读写**

功能对齐《简单 Todolist 需求规格说明书》FR-01～FR-09：新增（1～100 字符双重校验）、列表（完成删除线）、勾选切换、行内编辑（Enter 保存 / Esc 取消）、删除确认、全部/未完成/已完成筛选、一键清除已完成、未完成统计、SQLite WAL 持久化；参数化 SQL；单实例、应用菜单（设置 Ctrl+,、备份数据 Ctrl+B、打开数据目录、隐藏到托盘、退出）。另提供常驻托盘图标与设置项：关闭窗口时隐藏到托盘（默认开启）、最小化窗口时隐藏到托盘，托盘菜单可恢复窗口或退出。

v2/v3/v4 按《项目评估与克制迭代方向》落地：

- **不丢数据**：删除后弹出带「撤销」的提示，撤销按原 ID 恢复；清除已完成同样可撤销；启动时自动在 `backups/` 生成轮转快照，只保留最近 10 份
- **找得到**：标题与标签关键词搜索；按创建时间 / 更新时间排序；与三档状态筛选、标签筛选、清单筛选可组合
- **信息厚度**：截止日期、三档优先级、备注三个可空字段，新增与行内编辑均可写入
- **时间视角**：今日 / 所有日期两种视图，列表按「逾期、今天、之后、无日期」分组，逾期任务在标题下单独提示；默认进入今日视图（仍保留无日期任务）
- **标签（v3）**：任务可带最多 10 个标签（每个 20 字符），TokenField 回车添加并给出已用标签建议；点击行内标签即筛选，可一键清除；标签存于独立关联表，旧客户端不受影响
- **清单分组（v4）**：可新建、重命名、删除清单，任务在新增与编辑时选择归属；顶部下拉在「全部清单 / 收件箱 / 各清单」间切换，行内清单标签点击即筛选；删除清单时其中的任务自动移回收件箱
- **日常与维护分离**：主界面只保留添加、搜索、清单切换、状态筛选与列表；日期范围、排序、清单管理、清除已完成集中到「管理」弹窗，新增任务的高级字段默认折叠为「更多选项」
- **可升级**：`PRAGMA user_version` 版本表 + 幂等迁移，旧库启动自动补齐新列与新表；GitHub Actions 每次提交跑测试、vet 并产出 Windows 安装包

## 环境要求

- 开发构建：Go 1.27+（**本机 Go 为 32 位安装时需 `GOARCH=amd64` 构建**，SQLite 原生模块仅发布 amd64/arm64）
- 运行：Windows 10/11 x64，**无任何运行时依赖**（不装 .NET、不装 WebView2、不装 Node.js）
- mygo CLI 已作为 go.mod `tool` 固定：`go tool mygo …`

## 快速开始

```powershell
# 开发（改代码自动重建重启）
$env:GOARCH='amd64'; go tool mygo dev

# 测试（视图测试无窗口运行 + SQLite 数据层测试）
$env:GOARCH='amd64'; go test

# 构建打包（产物在 build\windows-amd64\）
$env:GOARCH='amd64'; go tool mygo build
```

构建产物：

| 文件 | 大小 | 说明 |
|---|---|---|
| `我的待办.exe` | ~11.8 MB | Go 可执行文件 |
| `Sqlitecore.dll` | ~2.1 MB | SQLite 原生模块（Zig 预编译，随 exe 分发） |
| `wo-de-dai-ban-setup-2.3.1-amd64.exe` | ~4.7 MB | NSIS 安装程序（首次构建自动下载 NSIS） |

运行目录 = exe + Sqlitecore.dll（+ icon.png），无其他依赖。

## 数据与备份

- 数据库默认路径：`%APPDATA%\SimpleTodolist\data\todolist.db`（与 .NET 桌面版一致）；环境变量 `TODOLIST_DB` 可覆盖
- 启动自动建库：`tasks` 表、`settings` 键值表、`tags` 与 `task_tags` 关联表、`lists` 清单表、`idx_tasks_completed`、`idx_tasks_created_at`、`idx_tasks_due_on`、`idx_tasks_list_id`、`idx_task_tags_tag` 索引、`trg_tasks_updated_at` 触发器，`PRAGMA journal_mode = WAL`、`foreign_keys = ON`、busy_timeout 5s
- 结构版本：`PRAGMA user_version`（当前 v4）。v1 建基础表，v2 幂等追加 `due_on` / `priority` / `notes`，v3 新建标签关联表并清理孤儿关联，v4 新建清单表并追加可空 `list_id`；迁移与版本号在同一事务提交，旧库启动自动补齐
- 启动自动备份：数据库旁 `backups/todolist-<时间戳>.db`，先写临时文件再改名，保留最近 10 份（可在 `main.go` 的 `backupKeep` 调整）
- 托盘与窗口行为设置保存在同一数据库的 `settings` 表中，随备份一并迁移
- 菜单 **文件 → 备份数据…**（Ctrl+B）：先 `PRAGMA wal_checkpoint(TRUNCATE)` 再复制数据库
- 菜单 **文件 → 打开数据目录**：资源管理器定位数据库文件

## 项目结构

```text
todolist-go/
├─ main.go         应用入口：单实例、启动备份、菜单、主窗口
├─ app.go          视图层：输入/搜索/排序/筛选/分组列表/统计/编辑/确认弹窗/设置
├─ tray.go         托盘图标、托盘菜单、从托盘恢复窗口
├─ store.go        数据层：SQLite CRUD、标签、清单、版本迁移、校验、统计、设置、备份轮转（参数化 SQL）
├─ main_test.go    视图与派生逻辑测试（ui.NewTester 无窗口点击/输入/断言）
├─ store_test.go   数据层测试（迁移、CRUD、字段校验、恢复、备份轮转、XSS/SQL 注入防护）
├─ .github/workflows/ci.yml  测试 + vet + Windows 安装包构建
├─ mygo.json       应用名称 / 标识 / 版本
└─ resources/      应用图标与托盘图标
```

## 技术要点

- **信号驱动**：视图函数仅运行一次，任务数据存于 `Signal`/`Memo`；搜索、排序、筛选、分组、统计均从全量任务信号派生，写操作后整体刷新
- **虚拟化列表**：`ui.List` 仅渲染可视行，万条任务内存与百条同级；分组标题用 `Header` 吸顶
- **删除可撤销**：`ToastAction` 提示期内可恢复，`Restore` 按原 ID、时间戳与标签重新插入
- **标签**：`ui.TokenField` 录入与建议；`tags` / `task_tags` 独立关联表，任务写入用事务保证一致
- **清单**：`lists` 表 + `tasks.list_id` 可空外键；查看某清单时新任务默认归入该清单，删除清单把任务移回收件箱
- **布局分层**：日常区与维护区用信号分开——`showFields` 控制高级新增字段折叠，`manage` 弹窗承载日期范围、排序、清单维护与清除
- **确认弹窗**：`ui.AlertDialog`（删除/清除均为 Destructive 按钮，回车默认安全项）
- **单实例**：`RequestSingleInstanceLock`，二次启动唤起已有窗口后退出
- **窗口记忆**：`StateKey` 记住上次位置与大小
- **托盘常驻**：`mygo.NewTray`（PNG 内嵌进二进制）；关闭/最小化按设置隐藏，托盘菜单恢复或退出，退出流程中不再拦截关闭

## 与原实现的对应关系

| 原（todolist/） | 本项目 |
|---|---|
| `desktop/`（C# .NET 4.8 + WebView2 + System.Data.SQLite） | `main.go` + `app.go` + `store.go`（Go + mygo） |
| `public/` 前端（HTML/CSS/JS，两版共用） | mygo `ui` 包原生组件（Go 代码绘制） |
| WebView2 消息桥 `ApiDispatcher` | 直接调用（单进程，无 IPC） |
| `src/schema.sql` | `store.go` 内置同版 DDL |
| NSIS `installer.nsi` | `mygo build` 自动生成安装程序 |

Node Web 版（`todolist/src/`）按重构决策保留，不在本项目范围内。

> AI生成
