---
name: godot
description: 在 Win10 的 agent-lab 开发 Godot 场景和 GDScript，用 Godot AI 调试、自动试玩、验证 UI 或角色物理运动。普通 Python 维护、引擎选型讨论无需使用。
---

仅限 Windows 10 的 `E:/APPS/godot/agent-lab`。先查 `project.godot`、目标场景及脚本，保留原游戏工程、存档和用户未保存的编辑。只读问题不启动游戏。

1. 在 `godot-ai` MCP 查 `session_manage(op="list")`，按完整 project_path 唯一匹配，后续调用带 session_id。查 `editor_state` 的场景、就绪状态和 is_playing。无连接时查 README-Agent.md 的启动说明；已有编辑器时不要另开或重启。项目不匹配、正在试玩或有未保存冲突时暂停写入。
2. 先读节点路径、属性类型和 InputMap。编辑场景用场景相对路径，修改脚本保持已有类型约定；修改后读回属性，检查解析错误。批量编辑先检查每步结果；回滚后复核内存和磁盘，保存只针对本次目标。
3. 用 `project_run` 指定测试场景并关闭 autosave，确认 helper_live。用 `game_manage` 查 get_scene_tree、get_node_info 和 get_ui_elements。点击前将 UI 矩形中心按实际游戏视口缩放和留白换算，点击后读回状态和 `editor_screenshot(source="game")`。暂停、单步后恢复原状态。松开模拟按键，仅停止自己启动的同一轮游戏。
4. `input_sequence` 以 process_frame 计时。测物理运动用项目根目录的 `.packages/venv/Scripts/python.exe .opencode/playtest.py`，它运行 lab.tscn，先验证零速度故障，再验证三次右移各 60 物理帧、松键停止。报告实测位移、失败阶段与证据目录。`compare.tscn` 只观察输入；测试探针不要带进发行包。
