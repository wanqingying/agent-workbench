# 从 Blender 到 Godot：做一个能在游戏里用的模型

2027-01-02 · Blender 5.3 / Godot 4.8 · 第一轮专项手册

**初学先读 [3D 游戏建模知识图谱](../game-art-map-2027-01-02/report.md)，做方案先看 [决策与行业复盘](../game-art-map-2027-01-02/decisions.md)。** 本目录保留工具细节与复现实验。以下问题能帮你决定何时打开哪一篇。

| 当前决策 | 上游要先知道什么 | 影响哪些后续工作 |
|---|---|---|
| [哪些形状需要真实几何？](01-modeling.md) | 镜头能看到哪些轮廓，部件怎么动 | 分件、表面展开、变形 |
| [是否值得单独做贴图？](02-uv-material.md) | 信息能否靠形体和共用材质表达 | UV、复用、变体成本 |
| [模型和游戏逻辑在哪分开？](03-godot.md) | 哪些会反复改，哪些需要独立控制 | 碰撞、重导与场景维护 |
| [需要哪种运动结构？](04-animation.md) | 哪些部分保持刚性，哪些连续弯曲 | 反过来决定造型和布线 |

我建议先做一只带活动上盖的补给箱。它能让新手在一个很小的作品上学会比例、硬表面、UV、材质、碰撞、枢轴和动作导出。之后用一截会弯曲的软管学习蒙皮。箱盖该绕轴转，软管需要连续变形，这个区别决定了从哪里开始布线。

## 按需查阅：四个工具行为的反例

1. **倒角数值没变，实际宽度可以差三倍。** 本机同设 0.06，薄板只切到 0.02。检查局部厚度和防重叠选项，再决定是否加段。见 [01 造型与布线](01-modeling.md) [S4]。
2. **打包边距和两岛净距要分开量。** 在 1024 贴图上，两个方岛设 Fraction = 8/1024，外沿留 8 像素，岛间量得 16 像素。见 [02 UV 与材质](02-uv-material.md) [S10–S12]。
3. **同为 12 个三角形，Godot 里可以是 8、14 或 24 个顶点。** 切缝、法线和材质边界的代价有重叠。见 [03 引擎交付](03-godot.md) [S13]。
4. **两条同名 NLA 轨道，导出结果可能是一段，也可能是两段。** Blender 手册同一页有容易误读的新旧说明；本机用两种模式测到了差异。见 [04 动作与蒙皮](04-animation.md) [S13, S23]。

四个数字结论均来自[本机实验记录与复现条件](05-lab.md)，引用指向解释机制的资料。最大的未知是实际项目镜头下的观感与性能：这组试验没有测帧率、遮挡、光照烘焙质量或复杂角色穿插。

## 按问题选学习来源

| 遇到的问题 | 先读什么 | 读完做什么 |
|---|---|---|
| 不知道从哪里下手 | [Blender Studio 制作流程](https://studio.blender.org/tools/pipeline-overview/asset-creation/modeling) 的比例、拓扑和 UV 部分 | 拿角色比大小，画出箱盖运动范围。影视制作的贴图规格不直接照搬。 |
| 不知道工具为什么失效 | [Blender 5.3 倒角](https://docs.blender.org/manual/en/5.3/modeling/modifiers/generate/bevel.html)、[切缝](https://docs.blender.org/manual/en/5.3/modeling/meshes/uv/unwrapping/seams.html) | 做一次故意失败的薄板和漏缝试验，找到哪项设置改变了结果。 |
| 只在拉远时出现脏边 | [Khronos 实时资产指南](https://github.com/KhronosGroup/3DC-Asset-Creation/blob/main/asset-creation-guidelines/RealtimeAssetCreationGuidelines.md) 的 UV Island Margins | 对比原图和缩小后的色块，分别查岛距与边缘填充。 |
| Blender 正常，GLB 不对 | [Blender glTF 导出器手册](https://docs.blender.org/manual/en/5.3/addons/scene_gltf2.html) 的 Meshes、Materials、Animation | 确认写进文件的顶点、通道、片段。 |
| GLB 正常，进游戏不对 | [Godot 高级导入](https://docs.godotengine.org/en/4.8/tutorials/assets_pipeline/importing_3d_scenes/advanced_import_settings.html)、[重定向](https://docs.godotengine.org/en/4.8/tutorials/assets_pipeline/retargeting_3d_skeletons.html) | 检查导入后的实例、资源路径、轨道值，再改源文件。 |

## 怎么使用这套笔记

按 01 → 04 做练习，每次只改一个变量，保留上次成功的导出。**第一次过关**：在目标镜头能认出箱子正面，盖子绕后缘打开，角色不会被装饰绊住；改一次箱体尺寸再导出，材质仍正确。**第二次过关**：关节弯曲时没有明显塌陷，能从动画文件和引擎分别说清谁在动。练习尺寸与检查方法是作者建议，未制作完整箱子或角色。

## 调研与证据边界

以新手实际会做错的决定为筛选条件，重点补充版本差异、跨软件约定和本机可复现的反例。无法检查模型训练集，无法断言某段网页从未被训练使用。此前已有的霜岩龙项目记录只用于选择学习方向，没有计入新证据。

纳入 23 页公开一手资料，预算 25 页，独立完成。Blender 手册与 Studio 归为同一来源，另两家为 Khronos 和 Godot。软件选项以对应软件的版本手册为单一依据；同一主题有多家来源不代表每个按钮都经两家验证。按版本筛选，截至 2027-01-02；23 页均未登记可确认的首次发布日期，页面更新日不充当发布日期，无可计算的发布日期窗口比例。Khronos 的 main 和 Studio 页面会变化。

登记的 30 条网页判断逐条核对后 30/30 有原文支持（100%），只衡量摘录对登记判断的支持。实验、推导和练习建议单列。未验证移动设备预算、生产级绑定和不同版本兼容性。

[来源编号及链接](sources.md) · [研究问题](outline.json) · [逐条摘录](evidence.jsonl) · [判断索引](claims.json) · [来源数据](sources.json)
