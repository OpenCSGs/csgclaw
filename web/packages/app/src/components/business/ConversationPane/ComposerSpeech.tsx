import { useCallback, useLayoutEffect, useRef, useState } from "react";
import { Mic, RotateCcw, Square, X } from "lucide-react";
import { transcribeAgentAudio } from "@/api/speechRecognition";
import { Button, Tooltip } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { localizeAPIError } from "@/shared/i18n";
import styles from "./ComposerSpeech.module.css";

type Stage = "idle" | "requesting" | "recording" | "transcribing" | "retry";
const maxBytes = 25 * 1024 * 1024;

export function ComposerSpeech({
  agentID,
  disabled,
  onActiveChange,
  onInsert,
  t,
}: {
  agentID: string;
  disabled: boolean;
  onActiveChange: (active: boolean) => void;
  onInsert: (text: string) => void;
  t: TranslateFn;
}) {
  const [stage, setStage] = useState<Stage>("idle");
  const [error, setError] = useState("");
  const insert = useRef(onInsert);
  const active = useRef<AbortController | null>(null);
  const recorder = useRef<MediaRecorder | null>(null);
  const recording = useRef<Blob | null>(null);

  const hasAudioOperation = stage !== "idle";
  useLayoutEffect(() => {
    if (!hasAudioOperation) return;
    onActiveChange(true);
    return () => onActiveChange(false);
  }, [hasAudioOperation, onActiveChange]);

  const releaseRecorder = useCallback(() => {
    const current = recorder.current;
    recorder.current = null;
    if (!current) return;
    current.ondataavailable = current.onstop = current.onerror = null;
    if (current.state !== "inactive") current.stop();
    current.stream.getTracks().forEach((track) => track.stop());
  }, []);

  useLayoutEffect(() => {
    insert.current = onInsert;
  }, [onInsert]);

  const cancel = useCallback(() => {
    active.current?.abort();
    active.current = null;
    releaseRecorder();
    recording.current = null;
    setStage("idle");
    setError("");
  }, [releaseRecorder]);

  useLayoutEffect(() => {
    if (disabled && active.current) cancel();
  }, [cancel, disabled]);

  useLayoutEffect(() => {
    return () => {
      active.current?.abort();
      releaseRecorder();
    };
  }, [releaseRecorder]);

  async function transcribe(audio: Blob, operation: AbortController) {
    setStage("transcribing");
    setError("");
    try {
      const result = await transcribeAgentAudio(agentID, audio, operation.signal);
      if (operation.signal.aborted) return;
      active.current = null;
      recording.current = null;
      const text = result.text.trim();
      setStage("idle");
      if (text) insert.current(text);
      else setError(t("speechNoText"));
    } catch (cause) {
      if (operation.signal.aborted) return;
      setStage("retry");
      setError(localizeAPIError(cause, t, t("errors.speech_provider_failed")));
    }
  }

  async function start() {
    if (active.current) return;
    const operation = new AbortController();
    active.current = operation;
    setStage("requesting");
    setError("");
    let stream: MediaStream | undefined;
    try {
      stream = await navigator.mediaDevices.getUserMedia({ audio: true });
      if (operation.signal.aborted) {
        stream.getTracks().forEach((track) => track.stop());
        return;
      }
      const type = ["audio/webm;codecs=opus", "audio/mp4", "audio/ogg;codecs=opus"].find((mimeType) =>
        MediaRecorder.isTypeSupported(mimeType),
      );
      const capture = new MediaRecorder(stream, type ? { mimeType: type } : undefined);
      recorder.current = capture;
      const chunks: Blob[] = [];
      let bytes = 0;
      capture.ondataavailable = ({ data }) => {
        if (!data.size) return;
        bytes += data.size;
        if (bytes > maxBytes) {
          cancel();
          setError(t("errors.speech_audio_too_large"));
          return;
        }
        chunks.push(data);
      };
      capture.onstop = () => {
        releaseRecorder();
        if (operation.signal.aborted) return;
        if (!bytes) {
          cancel();
          setError(t("errors.speech_audio_invalid"));
          return;
        }
        const audio = new Blob(chunks, { type: capture.mimeType });
        recording.current = audio;
        void transcribe(audio, operation);
      };
      capture.onerror = () => {
        cancel();
        setError(t("speechRecordingFailed"));
      };
      capture.start(1000);
      setStage("recording");
    } catch {
      stream?.getTracks().forEach((track) => track.stop());
      if (operation.signal.aborted) return;
      cancel();
      setError(t("speechRecordingFailed"));
    }
  }

  const supported =
    typeof navigator.mediaDevices?.getUserMedia === "function" && typeof globalThis.MediaRecorder === "function";
  const pending = stage === "requesting" || stage === "transcribing";
  const label = t(
    stage === "recording"
      ? "speechFinish"
      : stage === "requesting"
        ? "speechRequesting"
        : stage === "transcribing"
          ? "speechTranscribing"
          : stage === "retry"
            ? "retry"
            : "speechStart",
  );
  const Icon = stage === "recording" ? Square : stage === "retry" ? RotateCcw : Mic;

  function handleClick() {
    if (stage === "recording" && recorder.current?.state === "recording") {
      setStage("transcribing");
      recorder.current.stop();
    } else if (stage === "retry" && recording.current && active.current) {
      void transcribe(recording.current, active.current);
    } else if (stage === "idle") {
      void start();
    }
  }

  return (
    <div className={styles.root}>
      {pending || stage === "recording" ? (
        <span className="sr-only" role="status">
          {stage === "recording" ? t("speechRecording") : label}
        </span>
      ) : null}
      {error ? (
        <span className={styles.error} role="alert">
          {error}
        </span>
      ) : null}
      {stage === "retry" ? (
        <Button type="button" variant="tertiaryGray" size="sm" iconOnly aria-label={t("cancel")} onClick={cancel}>
          <X size={15} aria-hidden="true" />
        </Button>
      ) : null}
      <Tooltip content={supported ? label : t("speechUnsupported")} contentProps={{ side: "top" }}>
        <span>
          <Button
            type="button"
            variant={stage === "recording" ? "danger" : "tertiaryGray"}
            size="sm"
            iconOnly
            aria-label={label}
            loading={pending}
            disabled={disabled || !supported || pending}
            onClick={handleClick}
          >
            <Icon size={16} aria-hidden="true" />
          </Button>
        </span>
      </Tooltip>
    </div>
  );
}
