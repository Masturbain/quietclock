VERSION ?= v1.2.0
PREFIX  ?= /usr
DESTDIR ?=
LDFLAGS := -s -w -X main.Version=$(VERSION)

.PHONY: build test vet install uninstall clean

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/quietclock ./cmd/quietclock

test:
	go test -v -race ./...

vet:
	go vet ./...

install: build
	install -Dm755 bin/quietclock "$(DESTDIR)$(PREFIX)/bin/quietclock"
	install -Dm644 packaging/systemd/quietclock.service "$(DESTDIR)$(PREFIX)/lib/systemd/system/quietclock.service"
	install -Dm644 packaging/config/config.toml "$(DESTDIR)/etc/quietclock/config.toml"
	install -Dm644 LICENSE "$(DESTDIR)$(PREFIX)/share/licenses/quietclock/LICENSE"
	install -Dm644 README.md "$(DESTDIR)$(PREFIX)/share/doc/quietclock/README.md"

uninstall:
	rm -f "$(DESTDIR)$(PREFIX)/bin/quietclock"
	rm -f "$(DESTDIR)$(PREFIX)/lib/systemd/system/quietclock.service"
	rm -rf "$(DESTDIR)$(PREFIX)/share/licenses/quietclock"
	rm -rf "$(DESTDIR)$(PREFIX)/share/doc/quietclock"

clean:
	rm -rf bin dist
