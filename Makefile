VERSION ?= v1.4.1
PREFIX  ?= /usr
DESTDIR ?=
LDFLAGS := -s -w -X main.Version=$(VERSION)

.PHONY: build test vet fmt install uninstall clean

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/quietclock ./cmd/quietclock

test:
	go test -v -race ./...

vet:
	go vet ./...

fmt:
	gofmt -l -w .

install: build
	install -Dm755 bin/quietclock "$(DESTDIR)$(PREFIX)/bin/quietclock"
	install -Dm644 packaging/systemd/quietclock.service "$(DESTDIR)$(PREFIX)/lib/systemd/system/quietclock.service"
	install -Dm644 packaging/config/config.toml "$(DESTDIR)/etc/quietclock/config.toml"
	ln -sf quietclock "$(DESTDIR)$(PREFIX)/bin/powerprofilesctl"
	for n in net.hadess.PowerProfiles org.freedesktop.UPower.PowerProfiles; do \
		install -Dm644 packaging/dbus/$$n.conf "$(DESTDIR)$(PREFIX)/share/dbus-1/system.d/$$n.conf"; \
		install -Dm644 packaging/dbus/$$n.service "$(DESTDIR)$(PREFIX)/share/dbus-1/system-services/$$n.service"; \
	done
	install -Dm644 LICENSE "$(DESTDIR)$(PREFIX)/share/licenses/quietclock/LICENSE"
	install -Dm644 README.md "$(DESTDIR)$(PREFIX)/share/doc/quietclock/README.md"

uninstall:
	rm -f "$(DESTDIR)$(PREFIX)/bin/quietclock" "$(DESTDIR)$(PREFIX)/bin/powerprofilesctl"
	rm -f "$(DESTDIR)$(PREFIX)"/share/dbus-1/system.d/{net.hadess,org.freedesktop.UPower}.PowerProfiles.conf
	rm -f "$(DESTDIR)$(PREFIX)"/share/dbus-1/system-services/{net.hadess,org.freedesktop.UPower}.PowerProfiles.service
	rm -f "$(DESTDIR)$(PREFIX)/lib/systemd/system/quietclock.service"
	rm -rf "$(DESTDIR)$(PREFIX)/share/licenses/quietclock"
	rm -rf "$(DESTDIR)$(PREFIX)/share/doc/quietclock"

clean:
	rm -rf bin dist
