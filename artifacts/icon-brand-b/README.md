# B 方向图标实现证据

源码提交：`9efa0eddad503b31d3f25ef7c8434816d954d7d6`。证据 manifest 记录源码树 `0d93d02d83bbfeaee9e96a383baa5c0388119af0`、`sourceDirty=false`、`designCurrentHash=2589cdee680189d9`。旧 A/C 评审稿不在本实现或证据中。

## 可审阅入口

- App 图标：`evidence/app-icon/app-icon-128.png`，同目录有 16、32、64、128、256、512px 与元数据。
- 生产图标尺寸矩阵：`evidence/icon-matrix-dark-1x.png`、`icon-matrix-light-1x.png`；2x 文件使用明确标注的离屏渲染。
- 飞书详情：`evidence/feishu-detail.png`。
- 路由选中：`evidence/route-selected.png`。
- 路由离线：`evidence/route-offline.png`。
- current 对照：`evidence/html/current/`。
- 完整状态、尺寸、方法与 PNG 哈希：`evidence/manifest.json`、`evidence/app-icon/app-icon-metadata.json`。
- 运行日志：`logs/`。入库副本只去除了 ANSI 控制符和行尾空白，原始日志保留在 `dist/`。

## 生产设置窗口覆盖

这些图都来自生产 `SettingsWindowController`、同一个 `SettingsController` 和合成模型，窗口服务器实际截屏；没有连接当前 App、loopbackd 或真实飞书。

| 场景 | 文件 | 证明内容 |
|---|---|---|
| 正常画廊 | `gallery-connected.png` | 28pt 飞书品牌图、动态字母、正常卡片 |
| 画廊离线 | `gallery-offline.png` | Cindy／Codex 字母卡灰化；保留既有状态文案 |
| 来源错误 | `gallery-error.png` | 飞书品牌不变，黄色状态与“处理”按钮 |
| 未配置 | `gallery-unconfigured.png` | “可添加”中的飞书品牌图与“连接”按钮 |
| 即将支持禁用 | `gallery-disabled.png` | 滚到底部，整行 0.55 |
| stale | `gallery-stale.png` | 设置内容区整体禁用与降透明度 |
| 飞书详情 | `feishu-detail.png` | 详情头部品牌图、正常 badge |
| 飞书错误详情 | `feishu-detail-error.png` | 品牌不变，需要处理 badge |
| 智能体离线详情 | `agent-detail-offline.png` | 离线字母卡与状态 badge |
| 路由选中 | `route-selected.png` | Cindy 外层选中底板、选中端口、详情条 |
| 路由未选中 | `route-unselected.png` | 无选中头像／端口、无详情条 |
| 路由离线 | `route-offline.png` | Codex 灰色字母卡、灰点和详情条 |

## 尺寸与资源

- App：SVG 主稿、1024×1024 主图、10 张 iconset PNG；`build-app.sh` 生成 `.icns`，最终 bundle 校验通过。
- 飞书：官方站点 700×700 RGBA PNG，SHA-256 `a99925e6db13b5a72c64dde7ec4d9b63b8af6d84ec2e5fd2e7c975d00a519c3c`，原图未修改。来源与权限边界见 `docs/ASSETS.md`。
- 连接器：生产尺寸 28pt；同一 SwiftUI 组件输出 16／20／24／28／32／48pt 深浅背景矩阵。
- `check-icon-evidence.py` 共 86 项 PASS：尺寸、状态元数据、设计源哈希和实际 PNG SHA-256 均匹配。
- `check-icon-resources.py` 还会从主图重新派生 iconset，并用解码后的 BMP 像素摘要逐张比较，避免 PNG 编码差异造成误判。

## 实际执行的命令

```sh
python3 scripts/validate-design-current.py --bundle dist/icon-brand-b/opendesign-current.html
LOOPBACK_CHECK_LOG="$PWD/dist/icon-brand-b/check.sh.log" scripts/check.sh
scripts/build-app.sh --no-install
scripts/icon-evidence.sh
```

`icon-evidence.sh` 内部也会执行 `build-app.sh --no-install`。所有构建输出留在当前 worktree 的 `dist/`，没有安装、替换或重启当前 App／daemon。

## 剩余限制

- 本机屏幕为 1 倍；`window` 文件保存原生截图，1x／2x 矩阵是 `NSHostingView.layer.render(in:)` 的离屏结果，不能替代真实 Retina 屏验收。
- 设置窗口仍固定深色；浅色矩阵只验证图标的背景边界，不表示新增浅色主题。
- 没有真实飞书连接、真实错误、真实生产任务或增强对比度截图。所有来源和客户端状态都是合成 fixture。
- 没有打开 Finder 做视觉复核；App 图标证据来自最终 `.app` 的 `NSWorkspace.icon(forFile:)`。Dock 不适用，`LSUIElement=true`。
- 飞书详情的返回入口在现有内容区截图上边缘有裁切；本任务没有扩大范围去改详情布局。
- 画廊智能体仍沿用既有“已连接 · 离线”文案；本 PR 只新增图标灰化，没有改连接状态机或文案。
- 公开站点素材不等于开源许可。当前只按用户明确的个人自用、非商业范围审阅，不合并、不发布、不做品牌背书；未来公开分发需重新核对品牌指南和素材许可。
