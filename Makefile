# Keep Xcode jobs serial when multiple profiles are requested together.
.NOTPARALLEL:
.PHONY: help ipa ipa-ios16 ios-simulator ios16-simulator mobile-check
help:
	@echo 'make ipa / ipa-ios16          Unsigned device IPA (17+ / 16+)'
	@echo 'make ios-simulator / ios16-simulator   Simulator app (17+ / 16+)'
	@echo 'make mobile-check             Verify both profiles and keyboard tests'

ipa ipa-ios16 ios-simulator ios16-simulator mobile-check:
	@GOTOOLCHAIN=local GOPROXY=off GOWORK=off LC_ALL=C go run ./scripts/iosbuild $@
