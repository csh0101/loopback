// Package e2e 是端到端测试：在临时目录（LOOPBACK_DATA_DIR、LOOPBACK_SOCKET、LOOPBACK_CONFIG_DIR）
// 起真实的 Unix socket 服务，按协议收发（SPEC §19 Core Conformance）。
//
// 测试通过真实 loopbackctl 和隔离的 UI 测试客户端访问 loopbackd。
package e2e
