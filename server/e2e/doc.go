// Package e2e 是端到端测试：在临时目录（LOOPBACK_DATA_DIR、LOOPBACK_SOCKET、LOOPBACK_CONFIG_DIR）
// 起真实的 Unix socket 服务，按协议收发（SPEC §19 Core Conformance）。
//
// 第 0b 波只有最小流程（minimal_flow_test.go），经 internal/slice 的内存实现。
package e2e
