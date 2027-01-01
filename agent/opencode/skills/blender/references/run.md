# 执行与文件保护

## 新做静态道具

先查 `blender --version`；未加入 PATH 时用系统安装记录定位，Windows 可以从 `HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*` 的 `DisplayName` 和 `InstallLocation` 查找。核对目标版本的 `--help`。以下 PowerShell 在技能根目录运行，按实际安装路径调整：

```powershell
$b = 'E:\Program Files\Blender Foundation\Blender 5.3\blender.exe'
$s = (Resolve-Path ./scripts).Path
$out = Join-Path $env:TEMP "opencode/prop-$([guid]::NewGuid())"
& $b -b --factory-startup -Y --python-exit-code 1 -P "$s/prop.py" -- "$s/beacon.py" $out --max-tris 250
if ($LASTEXITCODE -ne 0) { throw "Blender failed: $out" }
Get-Content "$out/report.json"
```

此技能仅随 Windows 10 开发环境分发。输出目录用尚不存在的绝对路径。`--` 后是驱动参数。Blender 按顺序处理参数，异常退出码要放在 `-P` 前。`-Y` 禁止文件自动执行，显式 `-P` 和生成器仍能运行任意 Python；先读代码，未知来源文件用隔离环境处理。

`prop.py` 会清空当前场景两次，只能在全新后台进程使用。它执行指定 Python 文件的无参 `build()`，保存 `prop.blend`，应用修改器导出 `prop.glb`，清空后回读、测量和渲染 `hero.png`、`front.png`、`back.png`，最后写 `report.json`。样例应有 6 个网格对象、216 个三角形、3 种材质、高 1 米。`--max-tris` 可省略。生成器放任务目录，不改技能自带样例。

## 已有文件

跳过 `prop.py`。在新进程使用 `-b --factory-startup -Y "输入.blend" --python-exit-code 1 -P "检查.py"`。检查脚本先列场景、集合、对象、外链和丢失贴图。获准修改才另存；用新目录、绝对路径和 `bpy.ops.wm.save_as_mainfile(filepath=..., copy=True)`，检查返回含 `FINISHED`。重新打开副本确认相对贴图路径，原文件和依赖保持原样。

## 常见失败

- `FileExistsError`：保留失败现场，换新目录。退出非零或缺报告时，已有 GLB 也只能用于排查。
- `poll() failed`：查模式、活动对象和选择集；后台通常没有可用的 3D 视口。优先 `bpy.data`、`bmesh`；必要时先调用目标算子的 `.poll()`。
- 参数不识别：在目标 Blender 内打印 `list(bpy.ops.export_scene.gltf.get_rna_type().properties.keys())`；查同版 API。重载场景后重新获取对象引用。

一手资料：[命令行参数](https://docs.blender.org/manual/en/latest/advanced/command_line/arguments.html) · [Python 入门教程](https://docs.blender.org/api/current/info_quickstart.html) · [算子上下文](https://docs.blender.org/api/current/info_gotchas_operators.html)。
