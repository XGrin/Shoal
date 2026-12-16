# MyGo builds share generated files and Xcode output directories.
.NOTPARALLEL:
.PHONY: windows help macos windows-build windows-portable linux android ipa ipa-ios16 ios-simulator ios16-simulator mobile-check

export GOTOOLCHAIN := local
export GOPROXY := off
export GOWORK := off

macos: MACOS_ARCH ?= universal
engine-macos: MACOS_ARCH ?= arm64
WINDOWS_ARCH ?= amd64
LINUX_ARCH ?= amd64

help:
	@echo 'make engine                   Native shoald and shoalctl'
	@echo 'make engine-macos             macOS Engine (MACOS_ARCH=arm64 or amd64)'
	@echo 'make engine-windows           Windows Engine (WINDOWS_ARCH=amd64)'
	@echo 'make engine-linux             Linux Engine (LINUX_ARCH=amd64)'
	@echo 'make macos                    macOS app and DMG (MACOS_ARCH=universal)'
	@echo 'make windows                  Windows app and NSIS installer (WINDOWS_ARCH=amd64)'
	@echo 'make windows-portable         Windows app without installer'
	@echo 'make linux                    Linux packages (LINUX_ARCH=amd64)'
	@echo 'make android                  Android APK and AAB (all ABIs)'
	@echo 'make ipa / ipa-ios16          Unsigned device IPA (17+ / 16+)'
	@echo 'make ios-simulator / ios16-simulator   Simulator app (17+ / 16+)'
	@echo 'make mobile-check             Verify both iOS profiles and keyboard tests'

macos: platform = darwin/$(MACOS_ARCH)
windows-build windows-portable: platform = windows/$(WINDOWS_ARCH)
windows-portable: flags = -skip-installer
linux: platform = linux/$(LINUX_ARCH)
android: platform = android

macos windows-build windows-portable linux android:
	go tool mygo build -platform $(platform) $(flags)

# MyGo can report success after skipping NSIS. Check after staging completes.
windows: windows-build
	$(if $(wildcard build/windows-$(WINDOWS_ARCH)/*-setup-*.exe),,@echo "Missing Windows installer. Install NSIS (makensis) or run make windows-portable." && exit 1)

ipa ipa-ios16 ios-simulator ios16-simulator mobile-check:
	@LC_ALL=C go run ./scripts/iosbuild $@

.PHONY: engine engine-macos engine-windows engine-linux
engine: export GOOS = $(shell go env GOHOSTOS)
engine: export GOARCH = $(shell go env GOHOSTARCH)
engine-macos: export GOOS = darwin
engine-macos: export GOARCH = $(MACOS_ARCH)
engine-windows: export GOOS = windows
engine-windows: export GOARCH = $(WINDOWS_ARCH)
engine-linux: export GOOS = linux
engine-linux: export GOARCH = $(LINUX_ARCH)

engine engine-macos engine-windows engine-linux: export CGO_ENABLED = 0
engine engine-macos engine-windows engine-linux:
	go build -o build/engine/$(GOOS)-$(GOARCH)/ ./cmd/shoald ./cmd/shoalctl
