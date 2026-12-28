# CSGClaw SVG Icons

These files mirror the app icons in [the app icon components](../../src/components/business/Icons).

Most icons use `currentColor` so they inherit color from CSS. `rooms.svg` and `room-plus.svg` also reference `var(--panel-soft)` for their circular background when used inside the app. The composer send icon is exported as `send.svg`.

Workspace sidebar icons extracted from Lucide live alongside the existing set as `workspace-*.svg` files, for example `workspace-messages.svg`, `workspace-agents.svg`, and `workspace-models.svg`.

## Connector brand icons

Connector brand icons are official marks stored locally so the connector list does not depend on third-party CDNs at runtime. Trademarks remain the property of their respective owners.

| File                  | Connector       | Official source                                                                                                                          | SHA-256                                                            |
| --------------------- | --------------- | ---------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------ |
| `dingtalk.png`        | DingTalk        | `https://gw.alicdn.com/imgextra/i3/O1CN014ZbI6ZTEhdC0ttN2_!!6000000003783-2-tps-444-444.png` (favicon on `www.dingtalk.com`)             | `B3FB0715857DF5D23213B5265166FABCB7F7B4B290890D7B5682A027CF39C85D` |
| `wecom.png`           | WeCom           | `https://wwcdn.weixin.qq.com/node/wwnl/wwnl/style/images/independent/favicon/favicon_48h$c976bd14.png` (favicon on `work.weixin.qq.com`) | `5B95029B419B45AEF63F876B9BB8D86705FBFF36DA4C51DFDD9F2D63A1DE7F2A` |
| `tencent-meeting.png` | Tencent Meeting | `https://cdn.meeting.tencent.com/assets/next-website/logo128.png` (apple-touch-icon on `meeting.tencent.com`)                            | `40F08C632268086CFF8BBBBE6C292B95CCF5EFFBB1F7DFA9966592ED40DF48C9` |
| `kling.png`           | Kling AI        | `https://p4-kling.klingai.com/kcdn/cdn-kcdn112452/kling-homepage-aio/logo-180x180.png`                                                   | `6CB6F7857BE8C718A6D6768DA67389E169ABDACBE5402933378A19A812DA9995` |
