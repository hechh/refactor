# 规格变更

## Purpose

为订单取消提供只读资格预检：调用方在执行取消前能按订单号得到当前是否可取消，且预检本身不改变订单、不写库、不发事件。

## ADDED Requirements

### Requirement: 只读取消资格预检

系统 SHALL 提供取消资格预检用例，按订单号复用既有取消政策裁决，返回当前是否可取消，且不产生任何写入、事件或状态变化。

#### Scenario: 待发货订单预检为可取消

- **WHEN** 订单存在且处于待发货状态
- **THEN** 返回可取消，且订单状态、仓储写入与事件发布均未发生

#### Scenario: 已发货普通客户预检为不可取消

- **WHEN** 订单已发货且客户为普通等级
- **THEN** 返回可取消为假并携带 `ErrCancellationNotAllowed`，且不产生写入或事件

### Requirement: 预检复用既有错误语义

预检 SHALL 对非法订单号、订单不存在、客户不存在返回既有哨兵错误，不新增错误码，也不修改订单状态。

#### Scenario: 订单号为空白

- **WHEN** 请求的订单号为空或仅空白
- **THEN** 返回包装后的 `ErrInvalidOrderID`，且不访问仓储

#### Scenario: 订单不存在

- **WHEN** 订单号合法但仓储中没有该订单
- **THEN** 返回包装后的 `ErrOrderNotFound`，且不写库、不发事件

#### Scenario: 客户不存在

- **WHEN** 订单存在但其客户不在客户仓储中
- **THEN** 返回包装后的 `ErrCustomerNotFound`，且订单状态不变
