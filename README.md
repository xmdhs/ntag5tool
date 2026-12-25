# ntag5tool

基于纯 Go 标准库编写的 **NXP NTAG 5 (`NTP5332` / `NTA5332`)** Windows I2C 读写与调试命令行工具，通过系统内置驱动 `NTAG5Driver.sys`（设备节点 `\\.\SPBNFC01`）直接操控笔记本集成的 NFC Forum Type 5 / ISO 15693 双接口标签芯片（如 REDMI Book Pro 14 2025 等机型）。

- **零第三方依赖**：仅使用 Go 标准库 `syscall` 调用 Win32 `CreateFileW` / `DeviceIoControl` / `ReadFile` / `WriteFile`。
- **完整协议支持**：支持 User EEPROM、Config EEPROM、Session 寄存器、256B SRAM、自定义 GPIO（HPD）控制、Type 5 CC / NDEF（URI & Text）编解码及原始 I2C 收发。
- **内置写保护**：默认拦截配置区（`0x1000..0x109F`）写入，防止误改配置导致芯片失联或永久锁死。

---

## 环境要求

- Windows x64，已加载 `NTAG5Driver.sys` 且存在符号链接 `\\.\SPBNFC01`（例如 `ACPI\NTAG5332` 设备）
- 建议使用 **管理员权限** 运行终端（部分系统权限策略或小米电脑管家服务可能限制非管理员访问）
- 编译需要 Go 1.21+

---

## 编译

Windows 本机编译：

```powershell
go build -o ntag5tool.exe .
```

Linux / WSL 交叉编译 Windows x64 二进制：

```bash
GOOS=windows GOARCH=amd64 go build -o ntag5tool.exe .
```

运行单元测试：

```bash
go test -v ./...
```

---

## 快速上手

> **强烈建议第一步先备份 User EEPROM**（例如小米一碰妙享原始数据）：

```powershell
# 1. 查看芯片状态、配置寄存器、CC 头与 NDEF 预览（若返回 NACK/超时可加 -wake 先拉低 HPD）
.\ntag5tool.exe info
.\ntag5tool.exe -v -wake info

# 2. 备份 2048 字节 User EEPROM 到本地文件（注意：备份中可能包含本机蓝牙 MAC，请勿公开分享）
.\ntag5tool.exe dump backup.bin

# 3. 读取并解析当前 NDEF 记录
.\ntag5tool.exe ndef-read

# 4. 写入自定义 URI 或文本（写完后用手机触碰笔记本 NFC 区域即可触发）
.\ntag5tool.exe ndef-write-uri "https://example.com"
.\ntag5tool.exe ndef-write-text "Hello NTAG5!" en

# 5. 随时还原备份
.\ntag5tool.exe restore backup.bin
```

---

## 命令参考

### 全局参数

| 参数 | 说明 |
| --- | --- |
| `-dev <path>` | 指定设备路径，默认 `\\.\SPBNFC01` |
| `-v` | 打印每条底层 I2C TX/RX 原始字节帧 |
| `-lock` | 执行期间调用 `0x04000414` 锁定 SPB 连接，退出时自动 `0x04000418` 解锁 |
| `-wake` | 在 I2C 操作前通过 GPIO (`0x04000428`) 输出低电平 `0` 以退出 HPD 休眠 |

### 常用子命令

| 命令 | 说明 |
| --- | --- |
| `info` | 综合诊断：读取 `STATUS`、Session/EEPROM `CONFIG`、WDT/EH/ED/I2C/Security 配置、ECC 原厂签名与 NDEF 预览 |
| `status` | 读取并解析全部 Session 寄存器（`0x10A0` ~ `0x10AD`） |
| `watch [interval_ms]` | 实时轮询 `STATUS0/STATUS1`（默认 200ms），手机贴近时可观察 `NFC_FIELD_OK` / `NFC_IF_LOCKED` 变化 |
| `gpio <0\|1>` | 通过自定义 IOCTL `0x04000428` 写入 GPIO/HPD 电平（NTA5332：`0`=正常工作，`1`=Hard Power Down） |
| `dump <file> [blocks]` | 备份 User EEPROM 到二进制文件（默认 512 块 = 2048 字节） |
| `restore <file>` | 从二进制备份恢复 User EEPROM |
| `ndef-read` | 读取并解析 Type 5 Capability Container 及 NDEF TLV 记录 |
| `ndef-write-uri <url> [--init-cc]` | 写入 NDEF URI 记录（默认保留原有合法 CC 头；空白卡或传 `--init-cc` 时写入 4B CC） |
| `ndef-write-text <text> [lang] [--init-cc]` | 写入 NDEF UTF-8 文本记录 |
| `sram-read [blocks]` | 读取 256B SRAM 透传区（`0x2000` 起，最多 64 块） |
| `sram-write <hex\|text:...>` | 写入原始 Hex 或 `text:内容` 到 SRAM 透传区（`0x2000` 起） |
| `read-mem <block_hex> [count]` | 读取任意区域连续 `count` 个 4 字节块（User: `0x0000..0x01FF`, Config: `0x1000..0x1041`, SRAM: `0x2000..0x203F`） |
| `write-mem <block_hex> <hex> [--force-config]` | 向指定块写入 `4*N` 字节（写 `0x1000..0x109F` 配置区需显式附带 `--force-config`） |
| `read-reg <reg_block_hex> [byte_0..3]` | 通过 3 字节 `READ REGISTER` 读取 Session 寄存器（`0x10A0..0x10AD`） |
| `write-reg <reg_block_hex> <byte_0..3> <mask_hex> <val_hex>` | 通过 5 字节带掩码 `WRITE REGISTER` 修改 Session 寄存器 |
| `raw-wr <tx_hex> <rx_len>` | 直接调用 IOCTL `0x04000410`（I2C 原子 Write-Read） |
| `raw-write <tx_hex>` / `raw-read <rx_len>` | 直接调用 `WriteFile` / `ReadFile` |

---

## 驱动与芯片协议速查

### `NTAG5Driver.sys` IOCTL（`METHOD_BUFFERED`）

| IOCTL | 底层行为 | 用途 |
| --- | --- | --- |
| `0x04000400` / `0x04000404` | 返回 `STATUS_SUCCESS` | `OPEN` / `CLOSE` |
| `0x04000408` / `0x0400040C` | `IOCTL_SPB_LOCK/UNLOCK_CONTROLLER` | 锁定 / 解锁 SPB 控制器 |
| `0x04000410` | `IOCTL_SPB_EXECUTE_SEQUENCE` | 原子 Write-Read：`InBuf` 写入字节，`OutBuf` 读回字节 |
| `0x04000414` / `0x04000418` | `IOCTL_SPB_LOCK/UNLOCK_CONNECTION` | 锁定 / 解锁 SPB 连接 |
| `0x04000424` | `IOCTL_SPB_FULL_DUPLEX` | 全双工传输 |
| `0x04000428` | `IOCTL_GPIO_WRITE_PINS` | 自定义 GPIO 写入（1 字节 `0`/`1`，控制 HPD/使能脚） |

### NTAG 5 I2C 内存与帧格式（4 字节/块，16 位大端块地址）

- **读内存块**（`0x0000..0x01FF` / `0x1000..0x1041` / `0x2000..0x203F`）：WriteRead `TX=[BL_AD_H, BL_AD_L]` → `RX=4*N` 字节
- **写内存块**：Write `TX=[BL_AD_H, BL_AD_L, D0, D1, D2, D3]`（EEPROM 写后需等待 ~4–5ms 或轮询 `STATUS0.EEPROM_WR_BUSY`）
- **读 Session 寄存器**（`0x10A0..0x10AD`）：WriteRead `TX=[0x10, RegLow, ByteOffset]` → `RX=1` 字节
- **写 Session 寄存器**：Write `TX=[0x10, RegLow, ByteOffset, Mask, Value]`（仅 `Mask` 为 `1` 的位生效）

---

## 小米笔记本一碰妙享原始数据格式与重建方法

REDMI Book / 小米笔记本原厂在 User EEPROM 的前 **132 字节（Block `0x0000` ~ `0x0020`，共 33 块）** 写入了一条小米互联互通（`com.xiaomi.mi_connect_service`）一碰妙享 NDEF 记录；`0x0084` 之后为芯片出厂未用区。

如果丢失了原始备份文件，只需查出本机**蓝牙 MAC 地址**（17 字节大写冒号格式，如 `AA:BB:CC:DD:EE:FF`），即可按以下结构 100% 字节级重建并写回。

### 1. 字节结构分解（共 132 字节）

| 偏移 | 长度 | 原始 Hex | 含义 |
| --- | --- | --- | --- |
| `0x0000` | 4B | `E1 40 80 09` | **Type 5 CC 头**：`E1`=1B 寻址，`40`=v1.0 开放读写，`80`=1024B，`09`=支持多块读与锁块 |
| `0x0004` | 2B | `03 7D` | **NDEF Message TLV**：Type=`0x03`，Length=`0x7D`（125 字节） |
| `0x0006` | 3B | `D4 2A 50` | **NDEF Record 头**：`D4`（`MB=1, ME=1, SR=1, TNF=4` External Type），TypeLen=`42` (`0x2A`)，PayloadLen=`80` (`0x50`) |
| `0x0009` | 42B | `63 6F 6D 2E ... 79 70 65` | **NDEF Type ASCII**：`com.xiaomi.mi_connect_service:externaltype` |
| `0x0033` | 2B | `0A 4E` | **外层 Protobuf**：field 1 (`AttrAdvData`)，长度 78 字节 (`0x4E`) |
| `0x0035` | 2B | `08 01` | `AttrAdvData.versionMajor = 1` |
| `0x0037` | 2B | `10 0D` | `AttrAdvData.versionMinor = 13` |
| `0x0039` | 3B | `22 01 03` | `AttrAdvData.flags = 0x03` |
| `0x003C` | 11B | `2A 09` + `"MI-NFCTAG"` | `AttrAdvData.name = "MI-NFCTAG"` |
| `0x0047` | 2B | `38 0F` | `AttrAdvData.deviceType = 15`（NFC Tag） |
| `0x0049` | 2B | `4A 34` | `AttrAdvData.appsData`（field 9，长度 52 字节 `0x34`） |
| `0x004B` | 6B | `27 17 00 00 00 03` | `appsData` 头部：`0x2717`（小米厂商标识）+ `0x00000003`（目标设备类型 `3` = PC） |
| `0x0051` | 16B | `00 0E` + `"TAG_DISCOVERED"` | 子 TLV `0x00`：触发广播 `com.xiaomi.nfc.action.TAG_DISCOVERED` |
| `0x0061` | 8B | `65 06` + `"MIRROR"` | 子 TLV `0x65`：`actionSuffix = "MIRROR"`（触发 `com.miui.onehop.action.MIRROR` 妙享桌面/投屏） |
| `0x0069` | 19B | `01 11` + `"AA:BB:CC:DD:EE:FF"` | 子 TLV `0x01`：本机蓝牙 MAC 地址（17 字节大写 ASCII，如 `AA:BB:CC:DD:EE:FF`） |
| `0x007C` | 3B | `79 01 01` | 子 TLV `0x79`：附加能力/状态标志位 `0x01` |
| `0x007F` | 4B | `6A 02 FA 7F` | `AttrAdvData.appIds = [16378]`（packed varint `FA 7F` → `0x3FFA`） |
| `0x0083` | 1B | `00` | 4 字节块对齐补零 |

### 2. 一键重建并恢复（无需原备份文件）

1. 在 Windows PowerShell 中查看本机蓝牙 MAC（取形如 `AA:BB:CC:DD:EE:FF` 的大写地址）：

```powershell
Get-PnpDevice -Class Bluetooth | ForEach-Object {
    $id = $_.InstanceId
    if ($id -match 'DEV_([0-9A-F]{12})') { $matches[1] }
}
# 或在「设置 -> 蓝牙和其他设备」/ `getmac` / 设备管理器蓝牙适配器「高级」页查看本机蓝牙地址
```

2. 用 PowerShell 直接生成 132 字节原始镜像 `xiaomi_rebuild.bin` 并写回芯片（将下方 `AA:BB:CC:DD:EE:FF` 替换为你的实际蓝牙 MAC）：

```powershell
$mac = "AA:BB:CC:DD:EE:FF"  # 必须是 17 位大写冒号分隔格式
if ($mac -notmatch '^[0-9A-F]{2}(:[0-9A-F]{2}){5}$') { throw "Invalid MAC format" }

$prefix = [byte[]](
    0xE1,0x40,0x80,0x09,0x03,0x7D,0xD4,0x2A,0x50,
    0x63,0x6F,0x6D,0x2E,0x78,0x69,0x61,0x6F,0x6D,0x69,0x2E,0x6D,0x69,0x5F,0x63,0x6F,
    0x6E,0x6E,0x65,0x63,0x74,0x5F,0x73,0x65,0x72,0x76,0x69,0x63,0x65,0x3A,0x65,0x78,
    0x74,0x65,0x72,0x6E,0x61,0x6C,0x74,0x79,0x70,0x65,
    0x0A,0x4E,0x08,0x01,0x10,0x0D,0x22,0x01,0x03,0x2A,0x09,
    0x4D,0x49,0x2D,0x4E,0x46,0x43,0x54,0x41,0x47,
    0x38,0x0F,0x4A,0x34,0x27,0x17,0x00,0x00,0x00,0x03,
    0x00,0x0E,0x54,0x41,0x47,0x5F,0x44,0x49,0x53,0x43,0x4F,0x56,0x45,0x52,0x45,0x44,
    0x65,0x06,0x4D,0x49,0x52,0x52,0x4F,0x52,
    0x01,0x11
)
$macBytes = [System.Text.Encoding]::ASCII.GetBytes($mac)
$suffix = [byte[]](0x79,0x01,0x01,0x6A,0x02,0xFA,0x7F,0x00)

[System.IO.File]::WriteAllBytes("$PWD\xiaomi_rebuild.bin", $prefix + $macBytes + $suffix)
.\ntag5tool.exe restore .\xiaomi_rebuild.bin
```

> 若安装了小米电脑管家，也可在重启电脑或重新开关「小米澎湃智联 / 跨屏协作」后，由后台服务自动重写恢复。

---

## 安全与风险提示

1. **禁止随意修改 Config EEPROM（`0x1000..0x1041`）**：
   - `CH`（`0x1008`）、`NFC_GCH`（`0x100C`）及分区锁等位为硬件单向 OTP，锁定后**永久不可逆**。
   - 误改 `I2C_TARGET_ADDR`（`0x103E`）或禁用 I2C（`0x1037`）会导致 Windows 驱动无法再与芯片通信。
2. **切勿在手机 NFC App 中点击「锁定标签 / 设为只读（Make Read-Only）」**：
   - 若芯片出厂 `CONFIG_2.LOCK_BLK_SUP=1` 且未启用 NFC 写保护，手机发出的 ISO 15693 `LOCK BLOCK` 命令会被芯片执行，导致对应 User EEPROM 块**永久只读**。
3. **后台服务冲突**：
   - 系统自带的小米电脑管家/互联服务也会访问 `\\.\SPBNFC01`，并可能在重启或切换互联开关时重写 User EEPROM。调试时可配合 `-lock` 或临时暂停相关服务。
4. **隐私注意**：
   - 笔记本自带的碰一碰 NDEF 数据通常包含本机蓝牙 MAC 地址，切勿将导出的 `.bin` 备份文件直接上传到公开仓库。
