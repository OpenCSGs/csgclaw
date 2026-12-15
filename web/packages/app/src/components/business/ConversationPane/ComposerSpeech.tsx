import { useEffect, useRef, useState } from "react";
import { Mic, Pause, Play, Square } from "lucide-react";
import { transcribeAgentAudio } from "@/api/speechRecognition";
import { Button, Tooltip } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { localizeAPIError } from "@/shared/i18n";
import styles from "./ComposerSpeech.module.css";

type Stage = "idle" | "requesting" | "recording" | "paused" | "transcribing" | "retry" | "ready";
const maxBytes = 25 * 1024 * 1024;

export function ComposerSpeech({
  agentID,
  disabled,
  onInsert,
  t,
}: {
  agentID: string;
  disabled: boolean;
  onInsert: (text: string) => void;
  t: TranslateFn;
}) {
  const [stage, setStage] = useState<Stage>("idle");
  const [error, setError] = useState("");
  const [transcript, setTranscript] = useState("");
  const active = useRef<AbortController | null>(null);
  const recorder = useRef<MediaRecorder | null>(null);
  const recording = useRef<Blob | null>(null);

  function releaseRecorder() {
    const current = recorder.current;
    recorder.current = null;
    if (!current) return;
    current.ondataavailable = current.onstop = current.onerror = null;
    if (current.state !== "inactive") current.stop();
    current.stream.getTracks().forEach((track) => track.stop());
  }

  useEffect(() => {
    return () => {
      active.current?.abort();
      releaseRecorder();
    };
  }, []);

  async function transcribe(audio: Blob, operation: AbortController) {
    setStage("transcribing");
    setError("");
    try {
      const result = await transcribeAgentAudio(agentID, audio, operation.signal);
      if (operation.signal.aborted) return;
      recording.current = null;
      const text = result.text.trim();
      setTranscript(text);
      setStage(text ? "ready" : "idle");
      if (!text) setError(t("speechNoText"));
    } catch (cause) {
      if (operation.signal.aborted) return;
      setStage("retry");
      setError(localizeAPIError(cause, t, t("errors.speech_provider_failed")));
    }
  }

  async function start() {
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
          releaseRecorder();
          setStage("idle");
          setError(t("errors.speech_audio_too_large"));
          return;
        }
        chunks.push(data);
      };
      capture.onstop = () => {
        releaseRecorder();
        if (operation.signal.aborted) return;
        if (!bytes) {
          setStage("idle");
          setError(t("errors.speech_audio_invalid"));
          return;
        }
        const audio = new Blob(chunks, { type: capture.mimeType });
        recording.current = audio;
        void transcribe(audio, operation);
      };
      capture.onerror = () => {
        releaseRecorder();
        setStage("idle");
        setError(t("speechRecordingFailed"));
      };
      capture.start(1000);
      setStage("recording");
    } catch {
      stream?.getTracks().forEach((track) => track.stop());
      if (operation.signal.aborted) return;
      releaseRecorder();
      setStage("idle");
      setError(t("speechRecordingFailed"));
    }
  }

  function cancel() {
    active.current?.abort();
    releaseRecorder();
    recording.current = null;
    setStage("idle");
    setError("");
    setTranscript("");
  }

  const supported =
    typeof navigator.mediaDevices?.getUserMedia === "function" && typeof globalThis.MediaRecorder === "function";
  const capturing = stage === "recording" || stage === "paused";
  const pauseLabel = t(stage === "paused" ? "speechResume" : "speechPause");

  return (
    <div className={styles.root}>
      {stage === "idle" ? (
        <Tooltip content={t(supported ? "speechStart" : "speechUnsupported")}>
          <Button
            type="button"
            variant="tertiaryGray"
            size="sm"
            iconOnly
            aria-label={t("speechStart")}
            disabled={disabled || !supported}
            onClick={() => void start()}
          >
            <Mic size={16} aria-hidden="true" />
          </Button>
        </Tooltip>
      ) : null}
      {capturing ? (
        <>
          <span role="status">{t(stage === "paused" ? "speechPaused" : "speechRecording")}</span>
          <Button
            type="button"
            variant="tertiaryGray"
            size="sm"
            iconOnly
            aria-label={pauseLabel}
            title={pauseLabel}
            onClick={() => {
              const capture = recorder.current;
              if (capture?.state === "recording") {
                capture.pause();
                setStage("paused");
              } else if (capture?.state === "paused") {
                capture.resume();
                setStage("recording");
              }
            }}
          >
            {stage === "paused" ? <Play size={15} aria-hidden="true" /> : <Pause size={15} aria-hidden="true" />}
          </Button>
          <Button
            type="button"
            variant="tertiaryGray"
            size="sm"
            iconOnly
            aria-label={t("speechFinish")}
            title={t("speechFinish")}
            onClick={() => {
              const capture = recorder.current;
              if (capture && capture.state !== "inactive") capture.stop();
            }}
          >
            <Square size={15} aria-hidden="true" />
          </Button>
        </>
      ) : null}
      {stage === "requesting" || stage === "transcribing" ? (
        <span role="status">{t(stage === "requesting" ? "speechRequesting" : "speechTranscribing")}</span>
      ) : null}
      {stage === "ready" ? (
        <Button
          type="button"
          variant="tertiaryGray"
          size="sm"
          disabled={disabled}
          onClick={() => {
            onInsert(transcript);
            cancel();
          }}
        >
          {t("speechInsert")}
        </Button>
      ) : null}
      {stage === "retry" ? (
        <Button
          type="button"
          variant="tertiaryGray"
          size="sm"
          disabled={disabled}
          onClick={() => {
            if (recording.current && active.current) void transcribe(recording.current, active.current);
          }}
        >
          {t("retry")}
        </Button>
      ) : null}
      {stage !== "idle" ? (
        <Button type="button" variant="tertiaryGray" size="sm" onClick={cancel}>
          {t("cancel")}
        </Button>
      ) : null}
      {error ? (
        <span className={styles.error} role="alert">
          {error}
        </span>
      ) : null}
    </div>
  );
}
