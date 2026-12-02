# 技术设计

## 背景与约束

仓库示例以「可直接运行、可单测」为标准。本变更只涉及一个聚合与一个值对象，按领域规范不建立空的应用层或基础设施层。时间由调用方传入，领域层不读取系统时钟；不引入第三方依赖。

## 目标与非目标

**目标：**

- 用单聚合演示时段规则：时段合法性、同房间不重叠、取消窗口与取消状态，各由唯一位置裁决。
- 用可验证场景固定允许、拒绝与边界语义。

**非目标：**

- 不接入数据库、消息、时钟端口或 HTTP 入口。
- 不实现跨会议室协调、时区转换、重复预订日历同步或用户权限。

## 设计决策

- **时段值对象：** `TimeRange` 封装开始与结束，构造时要求 `start.Before(end)`；`Overlaps` 按半开区间判定 `a.start < b.end && b.start < a.end`，因此首尾相接不算重叠。
- **聚合根：** `Schedule` 持有会议室标识与预约映射，`Book` 依次检查：时段是否为过去、预约标识是否重复、是否与已有有效预约重叠；`Cancel` 依次检查：预约是否存在、是否已取消、是否已进入 2 小时取消窗口。每个条件只出现一次。
- **取消窗口：** 常量 `2h`；当 `now.After(start.Add(-2h))` 时拒绝，因此 `now` 恰好等于 `start-2h` 仍允许取消，边界唯一。
- **状态：** `BookingStatus` 只有 `Active` 与 `Cancelled`；拒绝路径先返回错误，不修改状态；已取消的预约不参与重叠判定。
- **公开 API：** `NewTimeRange(start, end time.Time) (TimeRange, error)`、`(TimeRange) Start() time.Time`、`(TimeRange) End() time.Time`、`(TimeRange) Overlaps(TimeRange) bool`、`NewSchedule(roomID string) (*Schedule, error)`、`(*Schedule) Book(id string, slot TimeRange, now time.Time) error`、`(*Schedule) Cancel(id string, now time.Time) error`、`(*Schedule) Status(id string) (BookingStatus, bool)`；错误变量 `ErrInvalidTimeRange`、`ErrPastBooking`、`ErrSlotOverlap`、`ErrDuplicateBookingID`、`ErrCancellationWindowClosed`、`ErrBookingNotFound`、`ErrBookingAlreadyCancelled`、`ErrInvalidSchedule`。
- **测试落位：** 模块级黑盒用例集中放在模块的 `test/` 目录。

## 风险与权衡

- 示例不涉及并发与持久化，不能证明真实存储或并发语义 → 演示范围内接受，验收报告记为「不适用」并写明依据。
- 固定 2 小时窗口不参数化 → 示例范围内接受；参数化会引入未被规格要求的配置面。
- 时区不处理，时间点由调用方保证可比 → 示例范围内接受；跨时区属于调用方责任。
