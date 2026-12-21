# Quava daemon (quavad) and command-line tool (quava).
#
#   make build           quavad + quava for every OS in GOOSES -> build/<os>-<arch>/
#   make build-linux     just Linux (likewise build-windows)
#   make lint            tidy, format, vet, lint and dead-code checks for every OS
#   make clean           remove build/
#
# Per-user Linux install (systemd user units in ~/.config/systemd/user):
#
#   make systemd         build, install and start the socket-activated daemon
#   make update-systemd  rebuild the binaries and restart the daemon
#   make stop-systemd    stop the daemon
#   make clean-systemd   uninstall everything, config included
#   make uinput          let this user inject input (udev rule + group); rm-uinput undoes it

.PHONY: build build-linux build-windows lint clean install-bin \
	systemd update-systemd stop-systemd clean-systemd uinput rm-uinput reply-prompt

CC         := gcc
PKG_CONFIG := pkg-config

# OSes the daemon and CLI must build and lint for.
GOOSES  := linux windows
MODULES := cli libquava quavad

BUILD_DIR := build
GOARCH    ?= $(shell go env GOARCH)
# Same flags as the release workflow.
GO_BUILD  := go build -trimpath -ldflags "-s -w"

BIN_DIR     := $(HOME)/.local/bin
SYSTEMD_DIR := $(HOME)/.config/systemd/user

# ---- Building -----------------------------------------------------------------

build: $(addprefix build-,$(GOOSES))

# go-build,<os>,<exe suffix>: quavad and quava for one OS.
define go-build
	@mkdir -p "$(BUILD_DIR)/$(1)-$(GOARCH)"
	GOOS=$(1) GOARCH=$(GOARCH) $(GO_BUILD) -o "$(BUILD_DIR)/$(1)-$(GOARCH)/quavad$(2)" ./quavad
	GOOS=$(1) GOARCH=$(GOARCH) $(GO_BUILD) -o "$(BUILD_DIR)/$(1)-$(GOARCH)/quava$(2)" ./cli
endef

build-linux:
	$(call go-build,linux,)

build-windows:
	$(call go-build,windows,.exe)

clean:
	rm -rf "$(BUILD_DIR)"


# Each OS is checked separately: a file tagged for one OS is invisible to the
# others, so a single pass misses half the code.
lint:
	@for m in $(MODULES); do (cd $$m && go mod tidy && go fmt ./...) || exit 1; done
	@for os in $(GOOSES); do \
		for m in $(MODULES); do \
			echo "==> $$m ($$os)"; \
			(cd $$m && GOOS=$$os go vet ./... && GOOS=$$os golangci-lint run && GOOS=$$os staticcheck ./...) || exit 1; \
		done; \
	done
	@# Dead code: Linux checks libquava too. Most of libquava only Linux uses
	@# yet, so a Windows build would report it all; Windows checks quavad only.
	@echo "==> deadcode"
	@cd quavad && out="$$(GOOS=linux deadcode ./... libquava/...)" && if [ -n "$$out" ]; then echo "$$out"; exit 1; fi
	@cd quavad && out="$$(GOOS=windows deadcode ./...)" && if [ -n "$$out" ]; then echo "$$out"; exit 1; fi


# quavad and quava for this machine, into BIN_DIR.
install-bin:
	mkdir -p "$(BIN_DIR)"
	go build -o "$(BIN_DIR)/quavad" ./quavad
	go build -o "$(BIN_DIR)/quava" ./cli

# Install a per-user, socket-activated quavad. The socket starts quavad the
# first time the CLI connects, and the daemon then keeps running normally.
systemd: uinput reply-prompt install-bin
	mkdir -p "$(HOME)/.config/quava" "$(SYSTEMD_DIR)"
	install -m 0644 systemd/quavad.service "$(SYSTEMD_DIR)/quavad.service"
	install -m 0644 systemd/quavad.socket "$(SYSTEMD_DIR)/quavad.socket"

	mkdir -p "$(HOME)/.local/share/bash-completion/completions" "$(HOME)/.local/share/zsh/site-functions"
	"$(BIN_DIR)/quava" completion bash > "$(HOME)/.local/share/bash-completion/completions/quava"
	"$(BIN_DIR)/quava" completion zsh > "$(HOME)/.local/share/zsh/site-functions/_quava"

	systemctl --user import-environment DISPLAY WAYLAND_DISPLAY XAUTHORITY XDG_RUNTIME_DIR XDG_SESSION_TYPE

	systemctl --user daemon-reload
	systemctl --user enable --now quavad.socket
	systemctl --user restart quavad.service
	systemctl --user restart quavad.socket
	@if ! echo ":$$PATH:" | grep -q ":$(BIN_DIR):"; then \
		echo 'export PATH="$(BIN_DIR):$$PATH"' >> "$(HOME)/.bashrc"; \
		echo "Added $(BIN_DIR) to PATH in .bashrc"; \
	fi

	@echo "Quava installed to systemd."

# Update the systemd binaries and restart the services to update quava, quavad, and the socket.
update-systemd: reply-prompt install-bin
	systemctl --user daemon-reload
	systemctl --user restart quavad.service
	systemctl --user restart quavad.socket

	@echo "Quava updated in systemd."

# Stop the systemd service, I use KDE-Connect (until Quava is mature enough)
stop-systemd:
	systemctl --user stop quavad.service
	systemctl --user daemon-reload

	@echo "Quava service stopped."

# Full purge of Quava from systemd, including the binary, config, and systemd unit files.
clean-systemd: rm-uinput
	# Stop and remove systemd services
	systemctl --user disable --now quavad.socket
	rm -f "$(SYSTEMD_DIR)/quavad.service" "$(SYSTEMD_DIR)/quavad.socket"
	rm -f "$(BIN_DIR)/quavad"
	rm -f "$(BIN_DIR)/quava"
	rm -f "$(BIN_DIR)/quava-reply-prompt"
	rm -f "$(HOME)/.local/share/bash-completion/completions/quava"
	rm -f "$(HOME)/.local/share/zsh/site-functions/_quava"
	rm -rf "$(HOME)/.config/quava"
	systemctl --user daemon-reload

	@echo "Quava uninstalled from systemd."

# Notification quick-replies need a small native GTK4 dialog instead of
# shelling out to zenity. Best-effort: if gtk4 dev files are missing, skip it
# rather than fail the whole install (quick-reply just won't be available).
reply-prompt:
	@mkdir -p "$(BIN_DIR)"
	@if $(PKG_CONFIG) --exists gtk4 2>/dev/null; then \
		$(CC) $$($(PKG_CONFIG) --cflags gtk4) -O2 -Wall -Wextra -o "$(BIN_DIR)/quava-reply-prompt" helpers/reply_prompt.c $$($(PKG_CONFIG) --libs gtk4) && \
		echo "Built quava-reply-prompt (notification quick-reply dialog)."; \
	else \
		echo "gtk4 development files not found; skipping quava-reply-prompt (notification quick-reply will be unavailable)."; \
	fi

# uinput permissions configuration
uinput:
	sudo groupadd -f quava-input
	sudo usermod -aG quava-input "$${USER}"
	echo 'KERNEL=="uinput", GROUP="quava-input", MODE="0660"' | sudo tee /etc/udev/rules.d/99-quava-uinput.rules
	sudo udevadm control --reload-rules
	sudo udevadm trigger --name-match=uinput
	@echo "uinput permissions configured. Log out and back in for group membership to take effect."

# Remove uinput permissions configuration
rm-uinput:
	sudo gpasswd -d "$(USER)" quava-input
	sudo rm -f /etc/udev/rules.d/99-quava-uinput.rules
	sudo udevadm control --reload-rules
	sudo udevadm trigger --name-match=uinput
	sudo groupdel quava-input
