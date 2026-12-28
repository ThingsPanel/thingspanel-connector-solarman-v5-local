# ThingsPanel Solarman V5 local (P048)
TP-819-v2 免费独立服务插件。仅限 Deye Micro inverter (Solarman V5 logger) 的有据可查的只读本地采集；不是云端 Solarman API，不是普通 Modbus TCP/RTU。固定 V5 TCP 私有封装承载 Modbus RTU，现有 T002 Deye hybrid 3p 设备模板与此微型逆变器型号和封装不同，不能复用；P001 HTTP 不适用。复用 ThingsPanel Kit service-go SDK v1.1.0 及第一方生命周期。

## 安装与配置
- 只连接运营人员已授权、已经可达的本地 logger，确认 V5 接口和 Deye Micro 具体机型/固件支持。默认端口 TCP 8899。无需也不会登录 Solarman 云、广播发现、尝试通用密码、修改 Wi-Fi/logger、重启、升级或写寄存器。V5 serial 不是访问认证，TCP 无加密；仅在已隔离受信网络使用，不能暴露公网。不同 logger 固件、原生 Modbus TCP 设备不适用，不尝试自动切换模式。
- host 是本地 hostname/IP，不含 URL/端口；port 默认8899，logger_serial 是数据采集棒的十进制非零 uint32 序列号（不是逆变器序号，示例为合成值）；modbus_id 默认1，范围1–247（不接受广播或未验证特殊地址）。logger serial 与 slave 用于响应严格匹配，同时稳定 hash 得到原始发现 device_number 和 remote_id，IP变化身份稳定。序列号可被仿冒，不能代替实体核验和网络隔离。
- timeout_seconds 2–30 默认10（整个三寄存器采样组）；interval_seconds 10–3600 默认30。管理员必须设置 SOLARMAN_ALLOWED_CIDRS 为具体开放的 logger IP/CIDR，managed mode 无默认放行，拒绝 /0、组播、link-local、mixed DNS 越界。限制帧大小、前导噪声、过期/keepalive 帧数量、截止时间。失败拒绝整组数据，发布 offline、退避重连，不补零。
- 仅三个固定 FC03、各两个 word 读取，V5 header length、outer checksum、结束字节、serial、sequence、response control/type、inner Modbus CRC、slave、FC/byte count 验证；明确支持 upstream 两个附加零 padding（先验有效 CRC）、有限合法 keepalive/stale frame 跳过，不回复/写入任何控制帧。每次采样只建一个连接，顺序读取三值，收集时间 UTC，不声称设备端同步原子采样。未知寄存器、命令、limit、FC06/FC16、任意写或认证配置均不支持。
- 示例 examples/deye-micro.json 使用保留文档地址；不是实际 logger。go build ./... 或本地 docker build -t local/solarman-v5:1.0.0 . 。按 Kit service-go 安装流程使用实际镜像 ID/签名目录，不直接使用示例零值 ID。SDK 注入 TP_PLUGIN_RUNTIME_TOKEN、CONNECTOR_SERVICE_IDENTIFIER=solarman-v5-local、CONNECTOR_INSTANCE_ID、THINGSPANEL_BACKEND_URL、TP_MQTT_BROKER。/health 端口9001。SERVICE_SYNC_INTERVAL 默认60秒；每个绑定独立 MQTT token 会话，解绑停止 worker。
- 仅当三个读点均合法才发布；部分值失败不报虚假历史。额定功率读点不支持的固件暂未覆盖（任务来源有手工 override，但本插件不伪造测量值或实现此 override）。

|固定 0 基地址|源语义|解码/缩放|遥测字段|
|---|---|---|---|
|86|Output active power|FC03 2 registers uint32s，低字先、高字后，寄存器字节 BE ×0.1|pv_ac_power_w|
|63|Total production|同上 ×0.1|pv_total_energy_kwh|
|16|Device rated power|同上 ×0.1|rated_power_w|
|采集器|真实观察时间|UTC RFC3339|observed_at|
不读取或推断限制功率、功率因数、光伏各路输入、储能或电网能量。字段值仅来自固定 P048 evcc 修订。额定功率零按源真实读数保留，不用于控制或设备能力推断。无效帧、Modbus exception 等拒绝。

## 验收
运行 go test -race -v ./... 和 go vet ./...。真实本地 TCP 合成 V5 回放、固定 golden request、CRC/字序、正值/零值、高字、两种 padding、异常/截断/错误身份/超限拒绝、SDK form/discovery、mock platform token rotation/恢复/解绑及真实本地 Mosquitto wire 测试。Linux arm64/amd64 可构建。隔离正式 v1.4.10 GitHub runner 有独立 workflow（仅手动 dispatch），模拟真实平台安装和设备绑定/历史秒时间戳/在线/解绑；不等同于真机测试、正式发布或市场审核。状态见 docs/acceptance.md。

## 证据与许可
来源：任务固定 evcc 458a0261dd771587cf944ce4dc2971eade9f9942 的 deye-mi-solarman.yaml 和 plugin/solarman.go；协议参考该插件固定 solarman-go v0.4.0 MIT tag（23e0e872869c7c26cfd7881ee5e7257335beb242）及 pysolarmanv5 公共协议文档。独立窄实现，不引入第三方通用写能力或原始源码控制路径，仅参考协议格式及点位事实并保留参考 MIT。实际厂家具体固件协议兼容未通过真机确认。来源哈希、查重证据、测试结果在 docs/。
SDK v1.1.0 由所有者 zjhong 在开放 PR #1 b9d144ebf337200717dd606f10512f69ebc5607b 明确授权覆盖 fa39f24。精确 SDK LICENSE / LICENSE_SCOPE、Go LICENSE/PATENTS 和第三方模块、参考协议 MIT 在 licenses/。本仓库免费基础第一方代码已获权利人 Apache-2.0 授权，范围见 LICENSE_SCOPE.md。

## 1.0.1 stock-installer compatibility candidate
Test-only candidate based on accepted licensed source b5ce1e994d757c8abf195a0efc80384bff3e02fa; not a release. Nonroot runtime UID:GID 65534:65534 for stock v1.4.10 importer. Operator must explicitly configure SOLARMAN_ALLOWED_CIDRS with authorized destination CIDR(s) before installing; no default and universal /0 forbidden. Read-only data scope and license notices unchanged. Synthetic platform evidence and physical hardware acceptance remain distinct.
