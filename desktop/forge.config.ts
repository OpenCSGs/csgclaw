import fs from "node:fs";
import path from "node:path";
import type { ForgeConfig } from "@electron-forge/shared-types";
import { MakerDeb } from "@electron-forge/maker-deb";
import { MakerDMG } from "@electron-forge/maker-dmg";
import { MakerMSIX } from "@electron-forge/maker-msix";
import { MakerSquirrel } from "@electron-forge/maker-squirrel";
import { MakerZIP } from "@electron-forge/maker-zip";
import { FusesPlugin } from "@electron-forge/plugin-fuses";
import { FuseV1Options, FuseVersion } from "@electron/fuses";
import { signWindowsFiles, assertWindowsSigningSupported } from "./src/shared/windowsSigning";
import {
  desktopArchForGoArch,
  DesktopPlatform,
  GoOperatingSystem,
  goArchForDesktopArch,
  goOSForDesktopPlatform,
} from "./src/shared/desktopEnvironment";
import {
  normalizeDesktopReleaseVersion,
  numericDesktopAppVersion,
} from "./src/shared/releaseVersion";
import { makeWindowsSetup } from "./scripts/make-windows-setup";
import {
  prepareSquirrelVendor,
  resolveElectronWinstallerVendor,
} from "./src/shared/squirrelVendor";
import { WINDOWS_UPDATE_HELPER_RESOURCE_NAME } from "./src/shared/windowsUpdateCoordinator";
import { WINDOWS_ROOT_LAUNCHER_RESOURCE_NAME } from "./src/shared/windowsRootLauncher";
import { prepareWindowsRootLauncher } from "./src/shared/windowsRootLauncherPackage";

const targetGoOS = process.env.CSGCLAW_DESKTOP_GOOS || goOSForDesktopPlatform(process.platform);
const targetGoArch = process.env.CSGCLAW_DESKTOP_GOARCH || goArchForDesktopArch(process.arch);
const targetElectronArch = process.env.CSGCLAW_DESKTOP_ARCH || desktopArchForGoArch(targetGoArch);
const isMacTarget = targetGoOS === GoOperatingSystem.MacOS;
const isWindowsTarget = targetGoOS === GoOperatingSystem.Windows;
const backendResources = path.resolve(
  __dirname,
  "out",
  "input",
  `${targetGoOS}-${targetGoArch}`,
  "backend",
);
const entitlements = path.resolve(__dirname, "resources", "entitlements", "macos.plist");
const iconDirectory = path.resolve(__dirname, "resources", "icons");
const macIcon = path.join(iconDirectory, "csgclaw-theme.icns");
const macDockLightIcon = path.join(iconDirectory, "csgclaw-dock-light.png");
const macDockDarkIcon = path.join(iconDirectory, "csgclaw-dock-dark.png");
const windowsTaskbarLightIcon = path.join(iconDirectory, "csgclaw-taskbar-light.ico");
const windowsTaskbarDarkIcon = path.join(iconDirectory, "csgclaw-taskbar-dark.ico");
const markLightIcon = path.join(iconDirectory, "csgclaw-mark-light.svg");
const markDarkIcon = path.join(iconDirectory, "csgclaw-mark-dark.svg");
const windowsIcon = path.join(iconDirectory, "csgclaw.ico");
const windowsUpdateHelper = path.resolve(
  __dirname,
  "out",
  "input",
  `${targetGoOS}-${targetGoArch}`,
  WINDOWS_UPDATE_HELPER_RESOURCE_NAME,
);
// The launcher and backend bundle are produced together by scripts/build.ps1
// (Windows) or scripts/package-desktop-backend.sh before pnpm make runs.
const windowsRootLauncher = path.resolve(
  __dirname,
  "out",
  "input",
  `${targetGoOS}-${targetGoArch}`,
  WINDOWS_ROOT_LAUNCHER_RESOURCE_NAME,
);
const squirrelVendorDirectory = path.resolve(__dirname, "out", "squirrel-vendor");
const linuxIcon = path.join(iconDirectory, "csgclaw.png");
const windowsIconURL =
  "https://raw.githubusercontent.com/OpenCSGs/csgclaw/main/desktop/resources/icons/csgclaw.ico";
const msixAssets = path.resolve(__dirname, "resources", "msix");
const appIcon = isMacTarget ? macIcon : isWindowsTarget ? windowsIcon : linuxIcon;
const adHocEntitlements = path.resolve(
  __dirname,
  "resources",
  "entitlements",
  "macos-adhoc.plist",
);
const updateConfig = path.resolve(__dirname, ".forge-generated", "desktop-update.json");
const desktopVersion = normalizeDesktopReleaseVersion(process.env.CSGCLAW_DESKTOP_VERSION);
const desktopAppVersion = numericDesktopAppVersion(desktopVersion);
const updateBaseURL = normalizeHTTPSBaseURL(process.env.CSGCLAW_DESKTOP_UPDATE_BASE_URL);
const windowsRemoteReleasesURL = normalizeHTTPSBaseURL(process.env.CSGCLAW_WINDOWS_REMOTE_RELEASES_URL);
const updateChannelsBaseURL = normalizeHTTPSBaseURL(
  process.env.CSGCLAW_DESKTOP_UPDATE_CHANNELS_URL ||
    "https://opencsg-public-resource.oss-cn-beijing.aliyuncs.com/csgclaw-desktop/channels",
);
fs.mkdirSync(path.dirname(updateConfig), { recursive: true });
fs.writeFileSync(
  updateConfig,
  `${JSON.stringify(
    { base_url: updateBaseURL || "", channels_base_url: updateChannelsBaseURL || "" },
    null,
    2,
  )}\n`,
  { mode: 0o600 },
);
const requestedMacSignIdentity = process.env.CSGCLAW_MACOS_SIGN_IDENTITY?.trim();
const hasAppleNotarizationCredentials = Boolean(
  process.env.APPLE_ID && process.env.APPLE_PASSWORD && process.env.APPLE_TEAM_ID,
);
const macSignIdentity =
  requestedMacSignIdentity || (!hasAppleNotarizationCredentials ? "-" : undefined);
const usesAdHocMacSignature = macSignIdentity === "-";
const skipMacSigning = process.env.CSGCLAW_MACOS_SKIP_SIGN === "1";
// The independent browser profile retains website sessions. Protect its cookies
// with Chromium's OS-backed encryption; application credentials stay in Go.
const enableCookieEncryption = true;
const windowsSign =
  process.env.CSGCLAW_WINDOWS_SIGN_TOOL && process.env.CSGCLAW_WINDOWS_SIGN_PARAMS
    ? {
        signToolPath: process.env.CSGCLAW_WINDOWS_SIGN_TOOL,
        signWithParams: process.env.CSGCLAW_WINDOWS_SIGN_PARAMS,
      }
    : undefined;
const windowsCertificate =
  process.env.CSGCLAW_WINDOWS_CERTIFICATE_FILE && process.env.CSGCLAW_WINDOWS_CERTIFICATE_PASSWORD
    ? {
        certificateFile: process.env.CSGCLAW_WINDOWS_CERTIFICATE_FILE,
        certificatePassword: process.env.CSGCLAW_WINDOWS_CERTIFICATE_PASSWORD,
      }
    : undefined;
// Keep every Windows artifact (app files, packaged launcher, installer, MSIX)
// on one signing configuration. Certificate-only credentials are valid
// @electron/windows-sign options too, not just MakerSquirrel inputs.
const windowsSigning = windowsSign ?? windowsCertificate;
if (isWindowsTarget) {
  assertWindowsSigningSupported(windowsSigning);
}
const windowsSetupName = `CSGClaw-Desktop-${desktopVersion}-${targetElectronArch}-Setup.exe`;
const windowsPackageChannel = resolveWindowsPackageChannel(
  process.env.CSGCLAW_DESKTOP_WINDOWS_CHANNEL,
);
const makeSquirrel = windowsPackageChannel !== "store";
const makeMSIX = isWindowsTarget && windowsPackageChannel !== "website";
const msixIdentity = makeMSIX
  ? requireEnvironmentVariables([
      "CSGCLAW_MSIX_IDENTITY_NAME",
      "CSGCLAW_MSIX_PUBLISHER",
      "CSGCLAW_MSIX_PUBLISHER_DISPLAY_NAME",
    ])
  : undefined;

const config: ForgeConfig = {
  packagerConfig: {
    appBundleId: "com.opencsg.csgclaw.desktop",
    appCategoryType: "public.app-category.developer-tools",
    appVersion: desktopAppVersion,
    asar: true,
    executableName: "CSGClaw",
    ...(isMacTarget
      ? {
          extendInfo: {
            NSMicrophoneUsageDescription: "CSGClaw uses the microphone to record audio for transcription.",
            NSAppTransportSecurity: {
              NSAllowsLocalNetworking: true,
            },
          },
        }
      : {}),
    extraResource: [
      backendResources,
      updateConfig,
      markLightIcon,
      markDarkIcon,
      ...(isMacTarget ? [macDockLightIcon, macDockDarkIcon] : []),
      ...(isWindowsTarget ? [windowsTaskbarLightIcon, windowsTaskbarDarkIcon] : []),
      ...(isWindowsTarget ? [windowsIcon, windowsUpdateHelper] : []),
      ...(isWindowsTarget && makeSquirrel ? [windowsRootLauncher] : []),
    ],
    icon: appIcon,
    name: "CSGClaw",
    ...(isMacTarget && !skipMacSigning
      ? {
          osxSign: {
            hardenedRuntime: true,
            entitlements,
            entitlementsInherit: entitlements,
            continueOnError: false,
            ...(macSignIdentity
              ? {
                  identity: macSignIdentity,
                  identityValidation: !usesAdHocMacSignature,
                  ...(usesAdHocMacSignature
                    ? {
                        timestamp: "none",
                        optionsForFile: (filePath: string) =>
                          path.extname(filePath) === ".app"
                            ? { entitlements: adHocEntitlements }
                            : {},
                      }
                    : {}),
                }
              : {}),
          },
        }
      : {}),
    ...(windowsSigning ? { windowsSign: windowsSigning } : {}),
    ...(hasAppleNotarizationCredentials
      ? {
          osxNotarize: {
            appleId: process.env.APPLE_ID!,
            appleIdPassword: process.env.APPLE_PASSWORD!,
            teamId: process.env.APPLE_TEAM_ID!,
          },
        }
      : {}),
  },
  rebuildConfig: {},
  makers: [
    ...(makeSquirrel
      ? [
          new MakerSquirrel({
            name: "csgclaw_desktop",
            iconUrl: windowsIconURL,
            setupIcon: windowsIcon,
            setupExe: windowsSetupName,
            vendorDirectory: squirrelVendorDirectory,
            ...(windowsRemoteReleasesURL
              ? { remoteReleases: windowsRemoteReleasesURL }
              : {}),
            ...(windowsSign ? { windowsSign } : windowsCertificate ?? {}),
          }),
        ]
      : []),
    ...(makeMSIX && msixIdentity
      ? [
          new MakerMSIX({
            packageAssets: msixAssets,
            createPri: true,
            logLevel: "warn",
            windowsKitVersion:
              process.env.CSGCLAW_MSIX_WINDOWS_KIT_VERSION || "10.0.26100.0",
            ...(windowsSigning ? { windowsSignOptions: windowsSigning } : {}),
            manifestVariables: {
              packageIdentity: msixIdentity.CSGCLAW_MSIX_IDENTITY_NAME,
              publisher: msixIdentity.CSGCLAW_MSIX_PUBLISHER,
              publisherDisplayName: msixIdentity.CSGCLAW_MSIX_PUBLISHER_DISPLAY_NAME,
              packageVersion: process.env.CSGCLAW_MSIX_PACKAGE_VERSION || desktopVersion,
              // Store-distributed MSIX requires Windows 10 1809 or later.
              packageMinOSVersion: "10.0.17763.0",
              packageDisplayName: "CSGClaw",
              appDisplayName: "CSGClaw",
              packageDescription: "CSGClaw Desktop",
              packageBackgroundColor: "transparent",
            },
          }),
        ]
      : []),
    new MakerZIP(
      updateBaseURL
        ? { macUpdateManifestBaseUrl: `${updateBaseURL}/${DesktopPlatform.MacOS}/${targetElectronArch}` }
        : {},
      [DesktopPlatform.MacOS],
    ),
    new MakerDMG({
      format: "ULFO",
    }),
    new MakerDeb({
      options: {
        bin: "CSGClaw",
        categories: ["Development"],
        genericName: "CSGClaw Desktop",
        homepage: "https://github.com/OpenCSGs/csgclaw",
        icon: linuxIcon,
        maintainer: "OpenCSG",
      },
    }),
  ],
  plugins: [
    new FusesPlugin({
      version: FuseVersion.V1,
      [FuseV1Options.RunAsNode]: false,
      [FuseV1Options.EnableCookieEncryption]: enableCookieEncryption,
      [FuseV1Options.EnableNodeOptionsEnvironmentVariable]: false,
      [FuseV1Options.EnableNodeCliInspectArguments]: false,
      [FuseV1Options.EnableEmbeddedAsarIntegrityValidation]: true,
      [FuseV1Options.OnlyLoadAppFromAsar]: true,
      [FuseV1Options.GrantFileProtocolExtraPrivileges]: false,
    }),
  ],
  hooks: {
    postPackage: async (_config, packageResult) => {
      if (!isWindowsTarget || !makeSquirrel) return;
      const resourceToolPath = path.join(
        resolveElectronWinstallerVendor(__dirname),
        "WriteZipToSetup.exe",
      );
      for (const outputPath of packageResult.outputPaths) {
        await prepareWindowsRootLauncher({
          appDirectory: outputPath,
          resourceToolPath,
          sign: windowsSigning
            ? async (launcherPath) => {
                await signWindowsFiles(windowsSigning, [launcherPath]);
              }
            : undefined,
        });
      }
    },
    preMake: async () => {
      if (isWindowsTarget && makeSquirrel) {
        prepareSquirrelVendor({
          desktopRoot: __dirname,
          launcherPath: windowsRootLauncher,
          destination: squirrelVendorDirectory,
        });
      }
    },
    postMake: async (_config, results) => {
      for (const result of results) {
        const setup = result.artifacts.find((file) => path.basename(file) === windowsSetupName);
        if (result.platform === "win32" && setup) {
          await makeWindowsSetup(
            setup,
            path.join(backendResources, "csgclaw", "bin", "winfsp-2.1.25156.msi"),
            windowsIcon,
            result.arch,
            desktopAppVersion,
            windowsSigning,
          );
        }
      }
      return results;
    },
    readPackageJson: async (_forgeConfig, packageJSON) => ({
      ...packageJSON,
      version: desktopVersion,
    }),
  },
};

function normalizeHTTPSBaseURL(rawURL: string | undefined): string {
  const value = rawURL?.trim();
  if (!value) {
    return "";
  }
  const parsed = new URL(value);
  if (parsed.protocol !== "https:" || parsed.username || parsed.password || parsed.search || parsed.hash) {
    throw new Error("CSGCLAW_DESKTOP_UPDATE_BASE_URL must be an HTTPS URL without credentials, query, or fragment.");
  }
  return parsed.toString().replace(/\/+$/, "");
}

function resolveWindowsPackageChannel(
  rawChannel: string | undefined,
): "website" | "store" | "all" {
  const channel = rawChannel?.trim().toLowerCase() || "website";
  if (channel === "website" || channel === "store" || channel === "all") {
    return channel;
  }
  throw new Error(
    "CSGCLAW_DESKTOP_WINDOWS_CHANNEL must be website, store, or all.",
  );
}

function requireEnvironmentVariables<const Name extends string>(
  names: readonly Name[],
): Record<Name, string> {
  const values = {} as Record<Name, string>;
  const missing: string[] = [];
  for (const name of names) {
    const value = process.env[name]?.trim();
    if (!value) {
      missing.push(name);
    } else {
      values[name] = value;
    }
  }
  if (missing.length > 0) {
    throw new Error(
      `Microsoft Store MSIX packaging requires: ${missing.join(", ")}.`,
    );
  }
  return values;
}

export default config;
