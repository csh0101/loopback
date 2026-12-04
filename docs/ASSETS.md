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

## 智能体品牌图标

2026-12-04 用户验收指出「Cindy Claude Code Codex Dsh 的图标都不对」。原先用首字母代表已接入智能体的方案已撤回；生产现在按协议里的规范化 `ClientView.name` 选择正式图片，不按 `display_name` 猜测品牌。未知智能体仍回退到动态字母，协议、28pt 尺寸、离线去色、外层选中底板和错误／禁用状态不变。

生产目录：`app/Sources/LoopbackApp/Resources/Brand/`。来源元数据：同目录 `AgentAssets.json`；静态哈希检查：`scripts/check-icon-resources.py`。

| 规范化 client name | 生产文件 | 实际来源与范围 | 原始尺寸／SHA-256 |
| --- | --- | --- | --- |
| `cindy` | `Cindy.png` | makecindy/cindy 官方仓库 `apps/desktop/resources/icon-master-1024.png`，固定 commit `8457cd23932e1aa1ff59e932f00f135d82dd2018`；[原始 URL](https://raw.githubusercontent.com/makecindy/cindy/8457cd23932e1aa1ff59e932f00f135d82dd2018/apps/desktop/resources/icon-master-1024.png)。与用户 60×60 参考图同为红底、同一人物和黑猫；用户图 `c749f73fadba8a0022c9cb67ea5f14197790b25c833c3ca319d457d1484b76c6` 仅作视觉对照。原字节未改色、未重绘、未裁切，未做 AI 放大；旧 `mark-dark.png` 与 Apache-2.0 归属已撤回。**公开分发许可未核实**，不能由项目归属推定授权。 | 1024×1024 RGBA 8-bit PNG、1,542,691 bytes；`bd2ba6074d010fc0682ebbd3a812a5d914a062401fd7e7423e518d5c15637989` |
| `claude-code` | `ClaudeCode.png` | Anthropic 官方 Claude 产品图标：[claude.ai/images/claude_app_icon.png](https://claude.ai/images/claude_app_icon.png)，来源页 [anthropic.com/claude-code](https://www.anthropic.com/claude-code)。本次检查的 `anthropics/claude-code@310ef75bcc816862fb61543c309ac7a5ebdb15eb` 没有图标文件，官方页面也未提供 Claude Code 专属图标，所以这里明确是 **Claude 通用产品图标，不是 Claude Code 专属图标**。文件未附独立素材许可证。 | 338×338；`c7b5642f810adfba78781592d9dec18d7eb376c7ebf403c4d882fb9d39f65408` |
| `codex` | `Codex.png` | OpenAI 官方站点图标：[openai.com/apple-touch-icon.png](https://openai.com/apple-touch-icon.png)，来源页 [openai.com/codex](https://openai.com/codex/)。本次检查的 `openai/codex@5a11878364b2e6bf9abcf7be520b71e4da88fd38` 和页面没有独立 Codex 图标文件，所以这里明确是 **OpenAI 通用产品图标，不是 Codex 专属图标**。文件未附独立素材许可证；公开使用时需重新核对 [OpenAI 品牌指南](https://openai.com/brand)。 | 180×180；`20e104394082ee2d501a2bd118ec36b8ae8bcf75c8ab5dee51c3a361e34f6837` |
| `dsh` | `Dsh.png` | 从本机 DeepSeek Harness 官方签名安装包只读提取，未启动或安装 App：`DeepSeek-Harness-macos-arm64.dmg` 内 `DeepSeek Harness.app/Contents/Resources/icon.png`。安装包 SHA-256 `c3a594d8990e96fb440f5bb63d72414c42c3e27b691b8056822a71ee97816028`；版本 `0.2.2-rc.1`，bundle id `com.deepseek.dsh`，Team ID `NAN929V4UM`。`codesign` 确认签名方为 Hangzhou DeepSeek Artificial Intelligence Co., Ltd，`spctl` 返回 Notarized Developer ID。官方更新源为 <https://download.deepseek.com/dsh-desk/feeds/mac-arm64/>；**公开下载直链未确认**，因此不把本机路径冒充公网 URL。 | 1024×1024；`12064ff340e65872715cb18e56cfa9d3afe294fed98c81807d39e230a030d972` |

当前四个图标都有可追溯来源，Dsh 不需要用户再补 SVG／PNG。若后续必须提供公开下载 URL，只需补 Dsh 的直链和品牌许可核对，不应拿其他 DeepSeek 图或重绘图代替。四张图均未裁切、未改色、未重绘；展示时只做等比缩放，离线时去色并降低透明度。

Cindy 生产主图是官方 1024×1024 RGBA 原件；用户 60×60、8989 bytes 图片只作视觉对照，不进入生产资源。人物头像在 16／20／24／28／32／48pt 下的辨识度仍必须由 Worker B 用真实窗口图判断；源图是 1024px 不代表所有显示尺寸都清晰，静态哈希和资源存在也不等于小尺寸可辨认。

OpenDesign 单文件稿件有 1 MiB 上限，不能靠提高校验上限塞入生产原图。稿件改用同仓库 `apps/mobile/assets/icon.png` 作为**仅 OpenDesign 预览、不是生产主图**：1024×1024 索引色 PNG、504,432 bytes，SHA-256 `f954fa4b955bdb828f0c18745123175d9244f5a0337091ddf51e7922f08ecc42`。它与参考图同一视觉内容，未重新编码、放大或使用第三方镜像；生产 `Cindy.png` 仍保持 RGBA 原字节。

本轮与飞书相同，仅限个人自用、非商业审阅，不对外发布、分发或做品牌背书。公开站点或签名安装包内提供图片，不等于附带独立商标授权；公开发行、分发或商业使用前，必须分别取得 Anthropic、OpenAI、DeepSeek 的品牌许可。Cindy 用户头像还需单独核实公开分发许可，不能由 makecindy/cindy 项目归属推定授权。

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
