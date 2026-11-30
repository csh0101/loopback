// Package artifacts 负责成果文件：分块上传与配额、两阶段写入与启动对账、UTI 策略与 quarantine、清理
// （SPEC §6.5.2、§13.3、§17.5）。它实现 core.ArtifactHooks。
//
// 本文件只冻结接口；实现由 P09（server/internal/artifacts/**、rpc/handlers_artifacts.go）完成。
package artifacts
