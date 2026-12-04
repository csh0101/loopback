# 设计变更包格式

OpenDesign 的稿件、批注和导出 HTML 只是提案，不能直接写入仓库。接受设计后，由人把结果整理为本目录下的变更包，经 Lead 批准后才修改 SwiftUI、SPEC 和当前设计快照。

## 文件

每个变更包包含：

- `AM-<编号>.md`：变更说明，编号必须已存在于 `docs/contracts/amendments.md`。
- `AM-<编号>.tokens.json`：可选的 JSON Patch（RFC 6902）数组，目标为 `design/current/tokens.json` 的 `tokens` 对象。路径形如 `/tokens/color.accent/value`。
- 改前/改后截图和指标：放在 `dist/design-current-v1/` 或 Lead 的 receipts 目录，只在本文件中引用，不复制进设计源。

Agent 图标不直接复制进 `design/current/`。`tools/sync_agent_icons.py` 从生产 `AgentAssets.json` 校验哈希和尺寸，生成 `resources/agents.js` 的离线数据 URL；单文件 OpenDesign bundle 再内联该模块。

## Markdown 必需的四节

```markdown
# AM-XXX：一句话标题

## 改了什么
组件、受影响的场景 ID、改前/改后图或证据路径、设计意图。

## token 变更
列出修改、增加、删除的 token，并说明对应的 `.tokens.json`；没有变化也要明确写“无”。

## 交互或文案变更
对应 SPEC §11 或其他条款；需要改规格时，写明 amendments 的 AM 编号和修订文字。

## 验收标准
受影响场景、像素阈值、取样点、对比度、人工复核项和重基线要求。
```

## 校验

`python3 scripts/validate-design-current.py` 会检查真实变更包的四节、AM 引用和 JSON Patch 格式，并用临时样例验证格式检查本身能接受合法包、拒绝缺节/坏 patch/未知 AM。没有真实变更包时，真实包计数为 0，临时样例仍会运行。

## 最小 JSON Patch 示例

```json
[
  {
    "op": "replace",
    "path": "/tokens/color.accent/value",
    "value": "#0071E3"
  }
]
```

不要把 OpenDesign 的完整 HTML 直接当作补丁，也不要在没有 AM 的情况下改变交互或产品行为。
