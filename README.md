# Orbit VPN

Windows x64 client inspired by Happ. The desktop window is native Flutter/Dart. The Go helper runs transport engines and handles system integration; its API is bound to loopback and uses a per-launch random token communicated through a private pipe.

## Windows build

Use the **OrbitVPN-Windows-x64** artifact from the [Flutter Windows workflow](../../actions/workflows/windows.yml). Open the inner `OrbitVPN-Windows-x64.zip`, extract the entire folder, and run `orbit_vpn.exe` next to `flutter_windows.dll`, `orbit-helper.exe`, `data/` and `xray/`. The executable is unsigned. Do not run it directly from inside the ZIP.

- **Auto** uses Proxy for an Xray profile and OpenVPN for a `.ovpn` profile. It does not silently fall back from an explicitly chosen TUN mode. Optional automatic server selection uses TCP latency (up to 16 profiles in the chosen group); it is separate from connecting on launch.
- **Proxy** configures the current Windows user's system HTTP proxy and restores it on disconnect, process exit, or next launch after a crash. It does not cover software that ignores the Windows proxy.
- **TUN · Xray** is experimental and needs administrator rights and the bundled Wintun DLL. It does not guarantee leak protection in every Windows/network configuration; disconnect or reboot if experimenting with another VPN concurrently leaves conflicting routes.
- **OpenVPN** needs [OpenVPN Community Edition](https://openvpn.net/community-downloads/) and its Windows driver, installed in the default Program Files directory, plus administrator rights. Import a standalone certificate-based `.ovpn` (`client`, `dev tun`, `<ca>`, `<cert>`, `<key>`). Configs with scripts, plugins, external file references or user/password prompting are not supported. This does not install OpenVPN Connect.
- Import local Xray JSON, TXT subscription lists, plain HTTPS subscriptions and QR images. Encrypted `happ://` subscriptions, arbitrary executable plugins, and disabling TLS validation are not supported. An imported file can contain multiple named server configurations. Group routing enabled uses the original Xray rules and DNS; disabled uses only the primary outbound and drops custom routing/DNS. Imported inbounds are never opened as provided. TCP/ICMP checks measure direct host reachability, and GET/HEAD use a temporary Xray instance. Use only configs you trust.
- No servers or access credentials are bundled. Profiles and subscription settings are stored locally per user in `%APPDATA%\OrbitVPN` (not an encrypted vault). The runner in this repository currently targets Windows; Android/iOS system VPN integrations and per-app routing are not implemented.

## Development

Go 1.26.x: `go test -race ./...`. The opt-in `TestXrayLoopback` uses two instances of real Xray, a synthetic VLESS credential, and a local HTTP endpoint. Run it with `ORBIT_TEST_XRAY` set to an official Xray executable; the Windows workflow sets this automatically. It checks the TUN configuration schema, not a real system-wide TUN session. No user attachments are used by CI.

Windows: install Flutter 3.38.9 (which includes Dart) and Visual Studio with Desktop development with C++. In `client/`, use `flutter create --platforms=windows --project-name orbit_vpn --no-pub .`, `flutter pub get`, `flutter analyze`, `flutter test` and `flutter build windows --release`. Build the helper with `go build -o client/build/windows/x64/runner/Release/orbit-helper.exe .` from the repository root and follow the Xray bundling step in `.github/workflows/windows.yml`.
