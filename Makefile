.PHONY: dev migrate test test-integration lint build check

dev migrate test test-integration lint build check:
	mise run $@
