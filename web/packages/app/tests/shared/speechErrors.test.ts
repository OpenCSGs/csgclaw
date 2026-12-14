import { createTranslator, localizeAPIError } from "@/shared/i18n";

test.each(["zh", "en"] as const)("speech API errors resolve in %s", (locale) => {
  const t = createTranslator(locale);
  for (const code of [
    "speech_audio_invalid",
    "speech_audio_too_large",
    "speech_model_not_configured",
    "speech_model_unavailable",
    "speech_provider_failed",
  ]) {
    const key = `errors.${code}`;
    expect(t(key)).not.toBe(key);
    expect(localizeAPIError({ status: 400, code, message: "Unexpected backend copy" }, t)).toBe(t(key));
  }
});
