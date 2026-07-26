BINARY := hyprhwmon
BUILD_DIR := bin
PREFIX ?= /usr/local
DESTDIR ?=

BINDIR := $(PREFIX)/bin
UDEVDIR := $(PREFIX)/lib/udev/rules.d

# User-local installs (PREFIX under $HOME) place the unit in the XDG data path and
# cannot install udev rules; system installs use the standard unit/rule locations.
ifeq ($(findstring $(HOME),$(PREFIX)),$(HOME))
  UNITDIR := $(PREFIX)/share/systemd/user
  USERINSTALL := 1
else
  UNITDIR := $(PREFIX)/lib/systemd/user
  USERINSTALL := 0
endif

.PHONY: all build test install install-udev clean

all: build

build:
	@mkdir -p $(BUILD_DIR)
	go build -trimpath -o $(BUILD_DIR)/$(BINARY) ./cmd/hyprhwmon

test:
	go test ./...

install: build
	install -Dm755 $(BUILD_DIR)/$(BINARY) $(DESTDIR)$(BINDIR)/$(BINARY)
	@mkdir -p $(DESTDIR)$(UNITDIR)
	sed "s|@BINDIR@|$(BINDIR)|" systemd/hyprhwmon.service.in > $(DESTDIR)$(UNITDIR)/hyprhwmon.service
	@chmod 644 $(DESTDIR)$(UNITDIR)/hyprhwmon.service
	@echo "Installed."
	@echo "Setup steps (see README — Setup):"
	@echo "  1. systemctl --user enable --now hyprhwmon.service"
	@echo "  2. (optional, full functionality) sudo hyprhwmon doctor --apply"

# One-time opt-in for user-local installs (udev rules always need root).
install-udev:
	install -Dm644 udev/99-hyprhwmon-powercap.rules /etc/udev/rules.d/99-hyprhwmon-powercap.rules
	udevadm control --reload
	udevadm trigger --action=add --settle -s powercap
	@echo "RAPL power counters unlocked"

clean:
	rm -rf $(BUILD_DIR)
