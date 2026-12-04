# 图标素材来源与使用边界

## 飞书品牌图形

生产资源：`app/Sources/LoopbackApp/Resources/Brand/Feishu.png`

- 来源页面：Lark 官方站点 <https://www.larksuite.com/>。页面 `<link rel="icon">` 直接引用下方官方 CDN 文件。
- 原始文件：<https://p16-hera-overseas.larksuitecdn.com/tos-mya-i-lojyj5t9n9/9b87226605154fb7b8141a9c94de22e9.png~tplv-lojyj5t9n9-origin.image>
- 获取日期：2026-12-04。
- 文件：700×700、RGBA PNG，未裁切、未改色、未重绘。
- SHA-256：`a99925e6db13b5a72c64dde7ec4d9b63b8af6d84ec2e5fd2e7c975d00a519c3c`。
- 该文件不是从本机 `/Applications/Lark.app` 提取，也不是来自第三方图标镜像。

用户在 2026-12-04 明确本次使用为个人自用、非商业，不对外发布、分发或做品牌背书；本次只创建审阅 PR，不合并或发布。公开站点提供素材不等于附带独立开源许可证，本记录也不声称已获得商标或额外素材授权。若以后要公开发行、分发、商业使用或用于品牌宣传，需要重新核对飞书／Lark 的品牌指南和素材许可。

`scripts/check-icon-resources.py` 固定上述尺寸与哈希，避免无声替换或改写来源文件。若官方素材更新，应同时更新本记录、哈希和真实截图。

## 回环 App 图标

方向 B 由用户在 2026-12-04 选为唯一实施方向；此前误选的 A 未下发实施，也未进入生产代码。

- 可编辑主稿：`app/Resources/AppIcon.svg`。
- 1024×1024 主图：`app/Resources/AppIcon.png`，SHA-256 `90902294ad75ea07a9435cbe0860a8757efcfb47a1ee60974e625788348a88f3`。
- 完整尺寸：`app/Resources/AppIcon.iconset/` 中 10 张 PNG，覆盖 16／32／128／256／512 的 1x 与对应 2x。
- 最终 `AppIcon.icns` 由 `scripts/build-app.sh --no-install` 使用 macOS 自带 `iconutil` 生成到隔离的 `dist/Loopback.app`，不把构建产物提交到仓库。

这套图形是项目自己的浅色底、深色回环和蓝色箭头，没有使用第三方品牌素材。菜单栏继续由 `ShellIcon.swift` 绘制 18pt 单色模板图，与彩色 App 图标不共享资源。

## 重新生成

```sh
# 只有修改 SVG 主稿时才需要 Chromium／ego-browser 渲染主图。
scripts/render-app-icon-master.sh

# 日常图标尺寸生成只需要 macOS 自带 sips。
scripts/render-app-icon.sh

# 构建和签名隔离的 dist/Loopback.app，不安装、不打开。
scripts/build-app.sh --no-install
```

飞书使用普通 PNG 加 SwiftPM resource bundle，而非 asset catalog，避免让 CLT-only 构建额外依赖完整 Xcode 的 `actool`。App 的 LaunchServices 图标使用独立 `.icns`，两者不混用。
