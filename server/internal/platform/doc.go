// Package platform 封装 macOS 平台能力：对端进程校验（getpeereid、LOCAL_PEERPID、bundle id）、
// 单实例文件锁（flock）、密钥存取（/usr/bin/security 与 0600 文件退路）（SPEC §6.1、§6.3、§16 F7、§9.4.1）。
//
// 文件归属：api.go、doc.go 为 P00；peer.go 为 P02；flock.go 为 P04；secrets.go 为 P16。
// 实现文件在 init() 里替换本包的构造变量（peerOf、bundleIDOf、tryLock、newSecretStore），不改 api.go。
package platform
