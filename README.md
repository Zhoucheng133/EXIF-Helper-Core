# EXIF Helper Core

[EXIF Helper](https://github.com/Zhoucheng133/EXIF-Helper) 的 Go 图像处理库。Flutter 通过 FFI 调用各平台的动态库，iOS 则将静态库链接到应用中。

## 从 Flutter 工程构建

在 Flutter 项目根目录执行以下命令。首次检出需要初始化 `core` 子模块。

```sh
git submodule update --init core
./build_core.sh                   # 当前桌面平台（macOS 或 Windows）
./build_core.sh macos ios android # 一次构建多个平台
./build_core.sh windows
./build_core.sh all               # 需要 macOS、Xcode、Android NDK 和 Windows 交叉编译器
```

脚本自动安装到现有的打包路径。使用 `CORE_INSTALL_ROOT=/tmp/exif-check ./build_core.sh macos` 可以将产物写入独立目录以便检查。

| 目标 | 产物 | 架构 |
| --- | --- | --- |
| macos | `macos/image.dylib` | Apple Silicon 和 Intel 通用库 |
| ios | `ios/libcore.xcframework` | arm64 真机及 arm64 模拟器 |
| android | `android/app/src/main/jniLibs/<ABI>/image.so` | arm64-v8a、armeabi-v7a、x86_64 |
| windows | `windows/image.dll` | x64 |

## 工具链

所有目标都需要 Bash、Go（版本见 `go.mod`）以及目标平台的 C 编译器。Windows 上可使用 Git Bash。

- macOS 和 iOS 需要 Xcode 及对应 SDK。最低部署版本与 Runner 一致，分别为 macOS 12 和 iOS 15。iOS 的 Debug 配置链接模拟器库，Release 和 Profile 配置链接真机库。
- Android 建议使用 NDK r28 或更新版本。默认选择 Android SDK 的 `ndk` 目录下最新的版本，也可通过 `NDK_PATH` 直接指定。默认 Android API 等级为 24，和当前 Flutter 工程的最低版本一致。
- Windows 使用 MinGW-w64 的 `x86_64-w64-mingw32-gcc`，也可以用 `WINDOWS_CC` 指定编译器命令。交叉编译可使用 Zig。

```sh
NDK_PATH=/path/to/ndk ANDROID_ABIS='arm64-v8a x86_64' ./build_core.sh android
WINDOWS_CC='zig cc -target x86_64-windows-gnu' ./build_core.sh windows
```

## 单独开发核心库

在本仓库目录中运行单元测试，或为当前桌面系统编译单架构产物。独立构建不会安装到 Flutter 工程。

```sh
go test ./...
mkdir -p build

# macOS
CGO_ENABLED=1 MACOSX_DEPLOYMENT_TARGET=12.0 go build -trimpath -buildmode=c-shared \
  -ldflags='-s -w -extldflags=-Wl,-install_name,@rpath/image.dylib' -o build/image.dylib .

# Windows x64（在 Git Bash 中）
CGO_ENABLED=1 GOOS=windows GOARCH=amd64 CC=x86_64-w64-mingw32-gcc \
  go build -trimpath -buildmode=c-shared -ldflags='-s -w' -o build/image.dll .

# iOS 真机和模拟器，生成 build/libcore.xcframework
./build_ios.sh

# Android arm64，以 macOS 主机为例
CC="$NDK_PATH/toolchains/llvm/prebuilt/darwin-x86_64/bin/aarch64-linux-android24-clang" \
  CGO_ENABLED=1 GOOS=android GOARCH=arm64 go build -trimpath -buildmode=c-shared \
  -ldflags='-s -w -extldflags=-Wl,-z,max-page-size=16384' -o build/image.so .
```

## Flutter 与原生库接口

`ProcessPhoto` 接受一个以空字符结束的 UTF-8 JSON 字符串，返回同样编码的 JSON 对象。调用方复制结果后必须调用一次 `FreeMemory`，错误结果也需要释放。若返回对象含有 `error`，请求失败。写入操作成功时返回 `{}`。

| op | 请求参数 | 结果 |
| --- | --- | --- |
| read | path | format、按 EXIF 方向校正后的 width 与 height、info |
| edit | path、output、patch | 仅修改 patch 中的字段。空字符串或 null 清除标签 |
| remove | path、output | 移除拍摄信息，必要时校正像素方向 |
| layer | width、height、options（须含 info） | 水印层的高度 height 与 Base64 编码的透明 PNG 数据 png。预览宽度上限为 2048 |
| mark | path、output、options | 按原始分辨率合成照片，输出文件不携带 EXIF |

编辑示例

```json
{"op":"edit","path":"in.jpg","output":"out.jpg","patch":{"camModel":"SL3","iso":"200","exposureTime":"1/500","latitude":null,"longitude":null,"altitude":null}}
```

除经纬度和海拔为数字外，编辑值均为字符串。经纬度需同时提供，三个定位字段同时传 null 会删除整个 GPS 目录。输出使用与输入相同的格式，路径不能指向原图。

水印示例

```json
{"op":"mark","path":"in.jpg","output":"print.jpg","options":{"mode":"bar","dark":false,"fields":["camMake","camModel","lenModel","focal","fNum","exposureTime","iso","captureTime","gps"],"place":"北京市 · 东城区"}}
```

`mode` 可选 `bar` 或 `overlay`，`dark` 仅影响横条底色。未传 `info` 时从照片读取，传入时请提供完整的编辑后信息。选中 `gps` 且照片具备经纬度时优先使用 `place`，留空则打印坐标。核心库不访问网络，不接收地图 Key。

Flutter 启动时通过 `SetPhotoFonts` 传入常规与粗体字体的字节及长度。库会复制数据，返回 1 表示注册成功。未注册字体时使用内置 Inter，中文地名需提供支持中文的字体。
