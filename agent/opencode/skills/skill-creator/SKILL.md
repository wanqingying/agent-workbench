---
name: skill-creator
description: 创建、修改或评测技能，优化触发描述与执行流程。Use for skill authoring and evals. 整本书提炼用 book-to-skill；只安装、同步或诊断环境用 agent-environment。
---

# 编写和验证技能

先读环境手册 `prompt-skill-tool-design.md`。从用户请求、现有操作记录或明确的失败例子提炼技能。确认使用者、输入、可观察结果、不可越过的边界，以及最容易误选的相邻技能。已知事实自行查证。

## 定位与编写

1. 保留旧版基线。托管技能改环境仓库 `agent/opencode/skills/<id>/SKILL.md`。项目专用技能放 `.opencode/skills/<id>/`。只要草案时放到约定的非加载位置。保持已有 ID、许可证和调用路径。
   新建或修改托管技能时，先核对命令、路径和依赖适用的平台。通用技能默认共享；专属技能按手册「技能」一节声明 `metadata.platforms`，并验证目标平台包含整个技能目录、其他平台跳过它。
2. `description` 写用户意图、结果和易混边界。正文给默认做法、确实需要的先后顺序、分支条件与验收。每次都重复的确定性动作优先用已有脚本；长示例放在有明确读取条件的参考文件。路径从技能基目录解析。
3. 选择性评测和执行评测分开。用自然语言测是否正确选择，显式指定 ID 测正文。旧版和新版在相同模型、权限、输入、工具和独立工作目录运行；新技能可用没有技能的版本作基线。不要让评测写入真实业务目标。
4. 检查结果、关键调用与副作用。漏选先看注册和描述；选对却失败，找第一处偏差，检查正文、引用路径或工具契约。保留未参与调优的例子复测。报告每组分母、失败例、耗时和已知限制。没有真实模型回放时分开报告静态检查与加载结果。

## 按需使用配套工具

- 记录用例和运行结果见 [schemas](references/schemas.md)。至少覆盖典型任务、近似反例和一次关键失败。主观质量给出代表性输出，由读者判断。
- 批量评测按 [grader](agents/grader.md) 评分，从技能目录运行 `python3 -m scripts.aggregate_benchmark <迭代目录> --skill-name <id>`；按 [analyzer](agents/analyzer.md) 检查异常和无区分度断言。需要盲评时用 [comparator](agents/comparator.md)。
- 已有可展示的评测数据时用 `python3 eval-viewer/generate_review.py <迭代目录> --skill-name <id> --benchmark <迭代目录>/benchmark.json --static <输出.html>`。无头环境提供可读文件和关键样例；避免公开敏感记录。
- 仅评估 Claude 专属工作流时看 [Claude 参考](claude-reference.md)。`claude -p` 的结果不能说明 OpenCode 的选择行为。按要求打包时再检查 `scripts/package_skill.py` 的依赖与格式约束。

托管环境用 `agent-environment` 预览，获准才应用。验证实际宿主加载的来源与描述，检查附带脚本能在任务目录运行。
