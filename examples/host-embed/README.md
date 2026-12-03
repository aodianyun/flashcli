# Host application embedding

An application installer can reuse an existing shared runtime instead of
shipping its own `flashserver`.

## Linux

```bash
tar -xzf flashserver-embed-linux-amd64.tar.gz
sudo ./flashserver-embed-linux-amd64/flashserver-setup \
  --backend native --bin-dir ./flashserver-embed-linux-amd64/payload \
  --prefix /usr --agent
```

Read `/run/flashcli/control.json`, then call the Agent API. To add the optional
desktop client:

```bash
install -Dm755 flashserver-embed-linux-amd64/ui/flashcli-desktop /usr/bin/flashcli-desktop
install -Dm644 flashserver-embed-linux-amd64/ui/flashcli-desktop.png \
  /usr/share/icons/hicolor/256x256/apps/flashcli-desktop.png
install -Dm644 flashserver-embed-linux-amd64/ui/flashcli-desktop.desktop \
  /usr/share/applications/flashcli-desktop.desktop
```

## Windows

```powershell
Expand-Archive flashserver-embed-windows-amd64.zip -DestinationPath .
.\flashserver-embed-windows-amd64\flashserver-setup.exe `
  --backend wsl --bin-dir .\flashserver-embed-windows-amd64\payload --agent
```

Read `%LOCALAPPDATA%\flashcli-desktop\agent\control.json`, then call the Agent
API. The optional UI is under `ui\flashcli-desktop.exe`.

## Rules

- Run setup once; later calls should use the Agent API.
- The shared runtime is installed once per machine (Linux) or per user
  (Windows WSL).
- Do not uninstall the shared runtime from a host application's uninstaller
  unless the user explicitly asks and no other application uses it.
- Use the token and endpoint from the control file; never hardcode a port.
