.PHONY: generate

# Builds winlaunch/*/winlaunch.exe from cmd/winlaunch. The same source gives the
# same bytes on every host; CI fails if the committed files are others.
generate:
	go generate ./...
