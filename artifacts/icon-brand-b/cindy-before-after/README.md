# Cindy 前后对比（Worker B，2026-12-04）

同一生产组件、同一份代码，只换 `app/Sources/LoopbackApp/Resources/Brand/Cindy.png`，两边都用 `IconSnapshotHarness` 截真实窗口：

| | 来源 | 尺寸 / 编码 | SHA-256 |
|---|---|---|---|
| 前 | e004e21 的 mark-dark（旧 Cindy.png） | 512×512 | `6c3bd6ccb99b3b13ebe4fdc1a76635a8f737a3b1f2bb369aba5a7acbeb84037a` |
| 后 | makecindy/cindy\@8457cd23 `apps/desktop/resources/icon-master-1024.png` | 1024×1024 RGBA，1,542,691 bytes | `bd2ba6074d010fc0682ebbd3a812a5d914a062401fd7e7423e518d5c15637989` |

- `before-e004e21-mark-dark/`：用旧 PNG 构建（xctest 内 bundle 的 Cindy.png 哈希核对为 6c3bd6cc…）后跑 harness 的 14 张原图和 manifest；构建后又换回新 PNG 并核对哈希。
- `cindy-row-*-x4.png`：矩阵 Cindy 行 16/20/24/28/32/48pt；`cindy-16pt-dark-window-x8.png` / `cindy-28pt-dark-window-x8.png`：16pt 和生产 28pt 的 ×8 最近邻放大；`cindy-state-row-x3.png`：28pt 正常 / 离线 / 选中 / 禁用 / 错误。
- `scenes-*.png`：harness 场景整窗（左前右后）。
- 所有 `*-window*` 图来自 CGWindowListCreateImage 的真实窗口截图，本机 1 倍屏；`offscreen-2x` 来自 layer.render 离屏 2x，不是 Retina 截图。放大都是最近邻，没有插值或改色。
- 重新生成：`scripts/icon-compare.swift`（裁切 / 拼图工具）和本目录由 `scripts/cindy-before-after.sh <before-dir>` 生成。
