// Package timers 是计时器巡检：清醒时间与时间跳变、搁置到点、24 小时提醒、离线判定、
// 摘要与保留期的持久化调度（SPEC §5.5、§18.7、§16 F16、§13.4、§12.3）。
//
// 本文件只冻结接口；实现由 P10（server/internal/timers/**）完成。
package timers
