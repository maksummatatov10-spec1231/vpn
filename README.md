# Orbit VPN

Flutter/Dart client for Windows x64 and Android, inspired by Happ. The Windows Go helper runs transport engines and handles system integration; its API is bound to loopback and uses a per-launch random token communicated through a private pipe. Android uses a native `VpnService` and checksum-verified libXray.

## Windows build

Use the **OrbitVPN-Windows-x64** artifact from the [Flutter Windows workflow](../../actions/workflows/windows.yml). Open the inner `OrbitVPN-Windows-x64.zip`, extract the entire folder, and run `orbit_vpn.exe` next to `flutter_windows.dll`, `orbit-helper.exe`, `data/` and `xray/`. The executable is unsigned. Do not run it directly from inside the ZIP.

- **Auto** uses Proxy for an Xray profile and OpenVPN for a `.ovpn` profile. It does not silently fall back from an explicitly chosen TUN mode. Automatic server selection measures every compatible profile across groups three times and rechecks up to eight Xray finalists through the actual proxy. Ranking prioritizes replies, then median latency, jitter and elapsed test time. It is separate from connecting on launch. Direct OpenVPN probes do not prove that its authenticated tunnel works.
- **Proxy** configures the current Windows user's system HTTP proxy and restores it on disconnect, process exit, or next launch after a crash. It does not cover software that ignores the Windows proxy.
- **TUN · Xray** is experimental and needs administrator rights and the bundled Wintun DLL. It does not guarantee leak protection in every Windows/network configuration; disconnect or reboot if experimenting with another VPN concurrently leaves conflicting routes.
- **OpenVPN** needs [OpenVPN Community Edition](https://openvpn.net/community-downloads/) and its Windows driver, installed in the default Program Files directory, plus administrator rights. Import a standalone certificate-based `.ovpn` (`client`, `dev tun`, `<ca>`, `<cert>`, `<key>`). Configs with scripts, plugins, external file references or user/password prompting are not supported. This does not install OpenVPN Connect.
- Import local Xray JSON, TXT subscription lists, plain HTTPS subscriptions and QR images. Encrypted `happ://` subscriptions, arbitrary executable plugins, and disabling TLS validation are not supported. An imported file can contain multiple named server configurations. Group routing enabled uses the original Xray rules and DNS; disabled uses only the primary outbound and drops custom routing/DNS. Imported inbounds are never opened as provided. TCP/ICMP checks measure direct reachability. Proxy GET/HEAD use a temporary Xray session; results include successful samples and the elapsed time. Auto testing uses proxied checks for UDP transports such as Hysteria2. Use only configs you trust.
- No servers or access credentials are bundled. Profiles and subscription settings are stored locally per user in `%APPDATA%\OrbitVPN` (not an encrypted vault). Closing the Windows window normally hides it in the notification area. Use the tray menu to change server or mode, show the window, or exit and disconnect.

## Android

Get the `OrbitVPN-Android` artifact from the [Flutter Android workflow](../../actions/workflows/android.yml). The sideloadable APK targets arm64 phones and x86_64 emulators and requires Android 8.0 or newer. Allow Android's VPN consent dialog to use the Xray TUN. The active tunnel runs in a foreground service; leaving the app does not stop it, and the service can be stopped in the app or from its notification when notifications are allowed. App management and direct probes are excluded from its own tunnel. Proxy HEAD and GET checks use a separate Android process and work without stopping the VPN tunnel. Windows system Proxy and OpenVPN are not included in the Android APK. iOS and per-app routing are not implemented.

### Android Quick Settings tile

From **Settings → Add tile to Quick Settings** on Android 13 or later, accept the system prompt. You can also add **Orbit VPN** manually from the Quick Settings edit screen. The tile toggles the last selected profile and shows its name when connected. It does not run a fresh catalog scan; select a profile in the app first and grant Android's VPN permission if prompted. Android chooses the active tile color.

## File import and latency checks

On both platforms, select multiple files in **Import → Select files** to add their profiles to the same group. A JSON document can also contain an array of profiles. The import validates every file independently and reports skipped files and profiles. Single-profile replacement still selects one file.

For Xray, the default manual check sends HTTPS HEAD through the selected outbound without applying group routing rules that could bypass it. Individual checks take three samples, group checks take one per profile, and the result opens a diagnostic with method, elapsed time and failure reason. TCP and ICMP are optional reachability checks, not proof of proxy traffic. Android runs its HTTPS probe separately from the VPN service.

## Visual and performance checks

The Windows workflow publishes PNGs captured by Flutter at desktop (1320 × 820) and phone (390 × 844) sizes. A separate test loads 900 synthetic profiles, checks that only nearby rows are built, and tests auto selection across both groups. The Android workflow also installs the release APK and captures a Pixel 6 emulator if available. These checks do not claim a refresh rate on end-user hardware.

## Development

Go 1.26.x: `go test -race ./...`. The opt-in `TestXrayLoopback` uses two instances of real Xray, a synthetic VLESS credential, and a local HTTP endpoint. Run it with `ORBIT_TEST_XRAY` set to an official Xray executable; the Windows workflow sets this automatically. It checks the TUN configuration schema, not a real system-wide TUN session. No user attachments are used by CI.

Windows: install Flutter 3.38.9 (which includes Dart) and Visual Studio with Desktop development with C++. In `client/`, use `flutter pub get`, `flutter analyze`, `flutter test` and `flutter build windows --release`. Build the helper with `go build -o client/build/windows/x64/runner/Release/orbit-helper.exe .` from the repository root and follow the Xray bundling step in `.github/workflows/windows.yml`.

## Design notes

[Happ compatibility and migration review (Russian)](docs/happ-review.ru.md).
