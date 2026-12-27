.PHONY: generate launchers licenses

# Everything generated that is committed. The same source gives the same bytes on
# every host; CI fails if the committed files are others.
generate: launchers licenses

# winlaunch/*/winlaunch.exe, from cmd/winlaunch.
launchers:
	go generate ./...

# The license texts and notices of the modules in go.mod, which the releases
# carry. Those in licenses/wine are the image's, Z:\usr\share\licenses\wine.
module = $$(go list -m -f '{{.Dir}}' github.com/$(1))

licenses:
	go mod download github.com/goccy/go-linux github.com/goccy/wine-image github.com/klauspost/compress
	mkdir -p licenses/go-linux licenses/wine-image licenses/compress
	cp "$(call module,goccy/go-linux)/LICENSE" "$(call module,goccy/go-linux)/THIRD-PARTY.md" licenses/go-linux/
	cp -R "$(call module,goccy/go-linux)/licenses" licenses/go-linux/
	cp "$(call module,goccy/wine-image)/LICENSE" "$(call module,goccy/wine-image)/THIRD-PARTY.md" licenses/wine-image/
	cp "$(call module,klauspost/compress)/LICENSE" licenses/compress/
	chmod -R u+w licenses
