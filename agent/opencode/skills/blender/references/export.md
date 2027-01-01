# GLB 交付与 Godot 验收

## 导出前

保留可编辑源文件、依赖、生成脚本和参数。确认项目使用 GLB、外部纹理 glTF 还是直接导入 `.blend`。新静态样件默认 GLB；直接导入 `.blend` 需要接收机器也能运行兼容的 Blender。源和预览放引擎扫描范围外，防止重复导入。

已有场景用明确的导出集合或选择集，排除背景、参考、灯光、摄影机、布尔切刀和其他 LOD。检查父节点、依赖骨架和必要挂点。约定单位和坐标转换只执行一次，用带方向标志的样件验证。不要为消除旋转数值而破坏层级。

## 回读

在空场景导入刚导出的文件。检查世界包围盒、对象和材质清单、三角形、贴图与动画。glTF 会三角化，UV 断缝和硬边可能增加顶点。按实例使用量、材质表面和引擎实际成本分别统计。

`scripts/prop.py` 仅处理独立静态网格，要求没有未实体化的程序实例、骨架、动画或额外辅助对象。`report.json` 的 `source` 是修改器求值后数据，`reimport` 是 GLB 回读数据。`bounds` 采用 Blender 世界坐标，顺序为最小、最大 XYZ。三角形按场景网格对象累加，共享网格会重复计数。

驱动拒绝空网格、零面积三角形、非有限坐标、回读包围盒变化和超过指定预算的结果。材质和对象清单要另外比较。它不检查流形、贴图打包、穿插、法规授权或 glTF 全规范；必要时用本地 [glTF-Validator](https://github.com/KhronosGroup/glTF-Validator) 检查格式，保留错误路径。

## Godot 4

1. 先在与目标同版本的临时项目中只放 GLB 和必要依赖。用 `godot --headless --path <目录> --import` 触发导入，查日志和退出码。不要对原项目清缓存。
2. 用 `load("res://prop.glb")` 获取 `PackedScene` 并 `instantiate()`。遍历根和后代的 `MeshInstance3D`，用 `mesh.get_faces().size() / 3` 统计三角形，检查表面材质。路标在 Godot 4.8 实测 6 个网格实例、216 个三角形。
3. 放在地面与已有角色旁，检查朝向、比例、贴地、旋转中心和碰撞。再用游戏镜头观察颜色、阴影、遮挡和可读性。动画逐片段播放。无头导入无法证明以上视觉效果。
4. 获准接入项目后按项目约定添加外层场景、碰撞和脚本，重新导入一次，确认手工设置和引用还在。

资料：[Blender glTF](https://docs.blender.org/manual/en/latest/addons/scene_gltf2.html) · [Godot 可用的 3D 格式](https://docs.godotengine.org/en/stable/tutorials/assets_pipeline/importing_3d_scenes/available_formats.html)。
