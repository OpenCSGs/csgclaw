import { useEffect, useState } from "react";
import { Button, Field, Select, TextInput } from "@/components/ui";
import {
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
  onChange: (selection: DriveWorkspace, point: string) => void;
};

function directoryKey(d: DriveDirectory) {
  return d.bucket + "/" + d.prefix;
}

export function DriveWorkspaceFields({ value, point, locale, canPick, onChange }: Props) {
  const t = createTranslator(locale);
  const [listing, setListing] = useState<DriveListing>();
  const [error, setError] = useState<unknown>();
  const [load, setLoad] = useState(0);
  const [browse, setBrowse] = useState<DriveDirectory>();
  useEffect(() => {
    const controller = new AbortController();
    setListing(undefined);
    setError(undefined);
    listDriveDirectories(browse, controller.signal)
      .then((data) => {
        if (!controller.signal.aborted) setListing(data);
      })
      .catch((err) => {
        if (!controller.signal.aborted) setError(err);
      });
    return () => controller.abort();
  }, [browse, load]);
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
    onChange({ ...d, user_id: listing.user_id }, point);
    setBrowse(d);
  };
  return (
    <>
      <Field label={t("driveRoot")}>
        <Select
          aria-label={t("driveRoot")}
          value={root ? directoryKey(root) : ""}
          placeholder={t("driveChooseRoot")}
          disabled={!listing}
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
              disabled={!listing}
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
      {!listing && !error && <span role="status">{t("driveLoading")}</span>}
      {error != null && (
        <div role="alert">
          {localizeAPIError(error, t)}{" "}
          <Button
            variant="secondaryGray"
            onClick={() => {
              setBrowse(undefined);
              setLoad((n) => n + 1);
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
