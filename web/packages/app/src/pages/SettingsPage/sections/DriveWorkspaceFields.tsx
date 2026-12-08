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
import styles from "../SettingsPage.module.css";

type Props = {
  value: DriveWorkspace;
  locale: LocaleCode;
  authenticated: boolean;
  onChange: (selection: DriveWorkspace) => void;
};

function directoryKey(d: DriveDirectory) {
  return d.bucket + "/" + d.prefix;
}

export function DriveWorkspaceFields({ value, locale, authenticated, onChange }: Props) {
  const t = createTranslator(locale);
  const [listing, setListing] = useState<DriveListing>();
  const [error, setError] = useState<unknown>();
  const [load, setLoad] = useState(0);
  const [browse, setBrowse] = useState<DriveDirectory>();
  const [defaultAddress, setDefaultAddress] = useState("");
  const [defaultsError, setDefaultsError] = useState<unknown>();
  const [defaultsRetry, setDefaultsRetry] = useState(0);
  const address = value.address ?? defaultAddress;
  const [connecting, setConnecting] = useState(false);
  const change = useRef(onChange);
  useLayoutEffect(() => {
    change.current = onChange;
  }, [onChange]);
  const justConnected = useRef<DriveListing | undefined>(undefined);
  const pending = useRef<AbortController | undefined>(undefined);
  const username = value.user_id.trim();
  useEffect(() => {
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
    if (!browse && justConnected.current && justConnected.current.user_id === username) {
      setListing(justConnected.current);
      justConnected.current = undefined;
      return;
    }
    const controller = new AbortController();
    listDriveDirectories({ address, ...(browse ?? { bucket: "", prefix: "" }) }, controller.signal)
      .then((data) => {
        if (!controller.signal.aborted) setListing(data);
      })
      .catch((err) => {
        if (!controller.signal.aborted) setError(err);
      });
    return () => controller.abort();
  }, [address, authenticated, username, browse, hasBucket, load]);
  const resetSelection = (nextAddress: string) => {
    pending.current?.abort();
    setConnecting(false);
    justConnected.current = undefined;
    setBrowse(undefined);
    setListing(undefined);
    setError(undefined);
    onChange({ address: nextAddress, user_id: "", bucket: "", prefix: "" });
  };
  const connect = async () => {
    pending.current?.abort();
    const controller = new AbortController();
    pending.current = controller;
    setConnecting(true);
    setError(undefined);
    try {
      const data = await connectDrive(address, controller.signal);
      if (controller.signal.aborted) return;
      const root = data.roots[0];
      justConnected.current = data;
      setBrowse(undefined);
      change.current({ address, user_id: data.user_id, ...root });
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
    onChange({ ...d, address, user_id: username });
    setBrowse(d);
  };
  return (
    <>
      <Field label={t("driveAddress")}>
        <div className={styles.driveInputRow}>
          <TextInput
            required
            aria-label={t("driveAddress")}
            value={address}
            onChange={(event) => resetSelection(event.currentTarget.value)}
          />
          <Button variant="secondaryGray" disabled={!authenticated || !address.trim() || connecting} onClick={connect}>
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
          <div className={styles.driveInputRow}>
            <TextInput
              aria-label={t("drivePrefix")}
              value={value.prefix}
              onChange={(e) => onChange({ ...value, prefix: e.currentTarget.value })}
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
              if (!username && address.trim()) void connect();
              else setLoad((n) => n + 1);
            }}
          >
            {t("driveRetry")}
          </Button>
        </div>
      )}
    </>
  );
}
