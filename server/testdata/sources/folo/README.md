# Folo 假事件源合同样例（AM-041 / W0）

本目录只描述 `sources.CandidateSource.Fetch` 的**内部合成合同**，不是 Folo 上游 API，也不证明真实端点、鉴权、分页、限流或更新/删除语义。真实 Folo 接口与凭据仍是 `OPEN`。

- `fetch-page.json`：空游标之后的一页两条合成收藏，`next_cursor` 非空且 `has_more=true`。
- 所有地址都使用保留域名 `example.test`；标题、作者和标识都是演示数据。
- 页内字段对应 `sources.RawFavorite`；适配器只解码与映射，core 负责规范化、去重、聚合和持久化。
- `NextCursor` 对 core 不透明；空游标表示从头拉取。`HasMore=false` 时不再翻页。
- 服务测试不得读取真实账号、环境凭据或网络响应，也不得把本样例当作真实连接验收证据。

机器检查：`cd server && go test ./internal/sources -run TestAM041SyntheticFoloFetchContract -count=1`。该测试只校验样例可解码、字段可映射和接口签名，不启动适配器。
