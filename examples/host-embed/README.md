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
sudo ./flashserver-embed-linux-amd64/install-ui.sh          # /usr
./flashserver-embed-linux-amd64/install-ui.sh ~/.local       # per user
```

## Windows

```powershell
Expand-Archive flashserver-embed-windows-amd64.zip -DestinationPath .
.\flashserver-embed-windows-amd64\flashserver-setup.exe `
  --backend wsl --bin-dir .\flashserver-embed-windows-amd64\payload --agent
```

Read `%LOCALAPPDATA%\flashcli-desktop\agent\control.json`, then call the Agent
API. To add the optional desktop client:

```powershell
.\flashserver-embed-windows-amd64\install-ui.ps1
```

## Rules

- Run setup once; later calls should use the Agent API.
- The shared runtime is installed once per machine (Linux) or per user
  (Windows WSL).
- Do not uninstall the shared runtime from a host application's uninstaller
  unless the user explicitly asks and no other application uses it.
- Use the token and endpoint from the control file; never hardcode a port.
