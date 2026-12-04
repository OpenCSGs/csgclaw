import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { Button, Field, Select, TextInput } from "@/components/ui";
import {
  connectDrive,
  getDriveDefaults,
  listDriveDirectories,
  type DriveWorkspace,
  type DriveDirectory,
  type DriveListing,
} from "@/api/driveWorkspace";
import type { LocaleCode } from "@/models/conversations";
import { createTranslator, localizeAPIError } from "@/shared/i18n";
import { pickLocalDirectoryPath } from "./runtimeOptionDirectoryPicker";
import styles from "./ProfileControls.module.css";

type Props = {
  value: DriveWorkspace;
  point: string;
  locale: LocaleCode;
  canPick: boolean;
  authenticated: boolean;
  onChange: (selection: DriveWorkspace, point: string) => void;
};

function directoryKey(d: DriveDirectory) {
  return d.bucket + "/" + d.prefix;
}

export function DriveWorkspaceFields({ value, point, locale, canPick, authenticated, onChange }: Props) {
  const t = createTranslator(locale);
  const [listing, setListing] = useState<DriveListing>();
  const [error, setError] = useState<unknown>();
  const [load, setLoad] = useState(0);
  const [browse, setBrowse] = useState<DriveDirectory>();
  const [defaultAddress, setDefaultAddress] = useState("");
  const [defaultsError, setDefaultsError] = useState<unknown>();
  const [defaultsRetry, setDefaultsRetry] = useState(0);
  const address = value.address ?? defaultAddress;
  const [accessKey, setAccessKey] = useState("");
  const [connecting, setConnecting] = useState(false);
  const latestDraft = useRef({ onChange, point });
  useLayoutEffect(() => {
    latestDraft.current = { onChange, point };
  }, [onChange, point]);
  const justConnected = useRef<DriveListing | undefined>(undefined);
  const pending = useRef<AbortController | undefined>(undefined);
  const username = value.user_id.trim();
  const keyRef = value.key_ref;
  useEffect(() => {
    setAccessKey("");
    setConnecting(false);
    return () => pending.current?.abort();
  }, [authenticated, address]);
  const hasBucket = Boolean(value.bucket);
  useEffect(() => {
    const controller = new AbortController();
    setDefaultsError(undefined);
    getDriveDefaults(controller.signal).then(
      (data) => {
        if (!controller.signal.aborted) setDefaultAddress(data.address);
      },
      (err) => {
        if (!controller.signal.aborted) setDefaultsError(err);
      },
    );
    return () => controller.abort();
  }, [defaultsRetry]);
  useEffect(() => {
    setListing(undefined);
    setError(undefined);
    if (!authenticated || !address || !username || (!browse && !hasBucket)) return;
    if (!browse && keyRef && justConnected.current?.key_ref === keyRef) {
      setListing(justConnected.current);
      justConnected.current = undefined;
      return;
    }
    const controller = new AbortController();
    listDriveDirectories(
      { address, user_id: username, key_ref: keyRef, ...(browse ?? { bucket: "", prefix: "" }) },
      controller.signal,
    )
      .then((data) => {
        if (!controller.signal.aborted) setListing(data);
      })
      .catch((err) => {
        if (!controller.signal.aborted) setError(err);
      });
    return () => controller.abort();
  }, [address, authenticated, username, keyRef, browse, hasBucket, load]);
  const resetSelection = (nextAddress: string) => {
    pending.current?.abort();
    setConnecting(false);
    justConnected.current = undefined;
    setBrowse(undefined);
    setListing(undefined);
    setError(undefined);
    onChange({ address: nextAddress, user_id: "", bucket: "", prefix: "" }, point);
  };
  const connect = async () => {
    pending.current?.abort();
    const controller = new AbortController();
    pending.current = controller;
    setConnecting(true);
    setError(undefined);
    try {
      const data = await connectDrive(address, accessKey.trim(), controller.signal);
      if (controller.signal.aborted) return;
      const root = data.roots[0];
      justConnected.current = data;
      setAccessKey("");
      setBrowse(undefined);
      latestDraft.current.onChange(
        { address, user_id: data.user_id, key_ref: data.key_ref, ...root },
        latestDraft.current.point,
      );
    } catch (err) {
      if (!controller.signal.aborted) setError(err);
    } finally {
      if (!controller.signal.aborted) setConnecting(false);
    }
  };
  const roots = listing?.roots ?? [];
  const root = roots
    .filter(
      (r) =>
        value.user_id === listing?.user_id &&
        value.bucket === r.bucket &&
        (!r.prefix || value.prefix === r.prefix || value.prefix.startsWith(r.prefix + "/")),
    )
    .sort((a, b) => b.prefix.length - a.prefix.length)[0];
  const choose = (d: DriveDirectory) => {
    if (!listing) return;
    onChange({ ...value, ...d, address, user_id: username }, point);
    setBrowse(d);
  };
  return (
    <>
      <Field label={t("driveAddress")}>
        <TextInput
          required
          aria-label={t("driveAddress")}
          value={address}
          onChange={(e) => resetSelection(e.currentTarget.value)}
        />
      </Field>
      <Field
        label={t("driveAccessKey")}
        hint={authenticated ? t("driveAccessKeyHint") : t("errors.drive_login_required")}
      >
        <div className={styles["runtime-option-input-row"]}>
          <TextInput
            type="password"
            autoComplete="off"
            placeholder={value.key_ref ? t("driveKeyConfigured") : undefined}
            aria-label={t("driveAccessKey")}
            disabled={!authenticated}
            value={accessKey}
            onChange={(e) => {
              resetSelection(address);
              setAccessKey(e.currentTarget.value);
            }}
          />
          <Button
            variant="secondaryGray"
            disabled={!authenticated || !address.trim() || !accessKey.trim() || connecting}
            onClick={connect}
          >
            {t(connecting ? "driveLoading" : "driveConnect")}
          </Button>
        </div>
      </Field>
      <Field label={t("driveRoot")}>
        <Select
          aria-label={t("driveRoot")}
          value={root ? directoryKey(root) : ""}
          placeholder={t("driveChooseRoot")}
          disabled={!authenticated || !listing}
          options={roots.map((d) => ({ value: directoryKey(d), label: directoryKey(d) }))}
          onValueChange={(key) => {
            const dir = roots.find((d) => directoryKey(d) === key);
            if (dir) choose(dir);
          }}
        />
      </Field>
      {value.bucket && (
        <Field label={t("drivePrefix")} hint={t("drivePrefixHint")}>
          <div className={styles["runtime-option-input-row"]}>
            <TextInput
              aria-label={t("drivePrefix")}
              value={value.prefix}
              onChange={(e) => onChange({ ...value, prefix: e.currentTarget.value }, point)}
            />
            <Button
              variant="secondaryGray"
              disabled={!authenticated || !listing}
              onClick={() => setBrowse({ bucket: value.bucket, prefix: value.prefix })}
            >
              {t("driveBrowse")}
            </Button>
          </div>
        </Field>
      )}
      {listing &&
        browse &&
        browse.bucket === value.bucket &&
        browse.prefix === value.prefix &&
        listing.children.length > 0 && (
          <Field label={t("driveSubdirectory")}>
            <Select
              aria-label={t("driveSubdirectory")}
              value=""
              placeholder={t("driveSubdirectory")}
              options={listing.children.map((name) => ({ value: name, label: name }))}
              onValueChange={(name) =>
                choose({
                  bucket: value.bucket,
                  prefix: [value.prefix.replace(/\/$/, ""), name].filter(Boolean).join("/"),
                })
              }
            />
          </Field>
        )}
      {authenticated && (browse || hasBucket) && address && username && !listing && !error && (
        <span role="status">{t("driveLoading")}</span>
      )}
      {(error != null || defaultsError != null) && (
        <div role="alert">
          {localizeAPIError(error ?? defaultsError, t)}{" "}
          <Button
            variant="secondaryGray"
            onClick={() => {
              if (defaultsError) setDefaultsRetry((n) => n + 1);
              if (accessKey) void connect();
              else setLoad((n) => n + 1);
            }}
          >
            {t("driveRetry")}
          </Button>
        </div>
      )}
      <Field
        label={t("driveMountPoint")}
        hint={t(listing?.platform === "windows" ? "driveMountWindowsHint" : "driveMountHint")}
      >
        <div className={styles["runtime-option-input-row"]}>
          <TextInput
            required
            aria-label={t("driveMountPoint")}
            value={point}
            onChange={(e) => onChange(value, e.currentTarget.value)}
          />
          {canPick && (
            <Button
              variant="secondaryGray"
              onClick={async () => {
                const dir = await pickLocalDirectoryPath();
                if (!dir) return;
                onChange(value, listing?.platform === "windows" ? dir.replace(/[\\/]$/, "") + "\\CSGClaw-Drive" : dir);
              }}
            >
              {t("drivePickDirectory")}
            </Button>
          )}
        </div>
      </Field>
    </>
  );
}
