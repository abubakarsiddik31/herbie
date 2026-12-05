import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { VoiceSettingsCard } from "./VoiceSettingsCard";
import { useVoicePrefs } from "./voicePrefs";

let config: Record<string, unknown> = {};
let speechBodies: Array<{ text: string; voice?: string }> = [];

const server = setupServer(
  http.get("*/api/voice/config", () => HttpResponse.json(config)),
  http.post("*/api/voice/speech", async ({ request }) => {
    speechBodies.push((await request.json()) as { text: string; voice?: string });
    return new HttpResponse(new Uint8Array([1]), { headers: { "Content-Type": "audio/mpeg" } });
  }),
);

beforeAll(() => server.listen({ onUnhandledRequest: "error" }));
beforeEach(() => {
  speechBodies = [];
  useVoicePrefs.setState({ voice: "", browserVoice: "" });
});
afterEach(() => {
  cleanup();
  server.resetHandlers();
  vi.unstubAllGlobals();
});
afterAll(() => server.close());

function renderCard() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <VoiceSettingsCard />
    </QueryClientProvider>,
  );
}

describe("VoiceSettingsCard", () => {
  it("lists the server voices and remembers the pick", async () => {
    config = { stt: true, tts: true, maxTTSChars: 4000, voices: ["alloy", "nova", "echo"], defaultVoice: "alloy" };
    renderCard();
    const select = await screen.findByLabelText("Voice");
    await waitFor(() => expect(screen.getByRole("option", { name: "nova" })).toBeInTheDocument());
    expect(screen.getByRole("option", { name: "Default (alloy)" })).toBeInTheDocument();
    await userEvent.selectOptions(select, "nova");
    expect(useVoicePrefs.getState().voice).toBe("nova");
    expect(select).toHaveValue("nova");
  });

  it("previews with the chosen server voice", async () => {
    config = { stt: false, tts: true, maxTTSChars: 4000, voices: ["alloy", "nova"], defaultVoice: "alloy" };
    useVoicePrefs.setState({ voice: "nova" });
    URL.createObjectURL = vi.fn(() => "blob:p");
    URL.revokeObjectURL = vi.fn();
    vi.stubGlobal("Audio", class {
      onended: (() => void) | null = null;
      onerror: (() => void) | null = null;
      pause() {}
      play() { queueMicrotask(() => this.onended?.()); return Promise.resolve(); }
    });
    renderCard();
    await waitFor(() => expect(screen.getByRole("option", { name: "nova" })).toBeInTheDocument());
    await userEvent.click(screen.getByRole("button", { name: /Preview voice/ }));
    await waitFor(() => expect(speechBodies).toHaveLength(1));
    expect(speechBodies[0].voice).toBe("nova");
    expect(speechBodies[0].text).toMatch(/how I will sound/);
  });

  it("falls back to the default when the saved voice is no longer offered", async () => {
    config = { stt: false, tts: true, maxTTSChars: 4000, voices: ["alloy"], defaultVoice: "alloy" };
    useVoicePrefs.setState({ voice: "retired" });
    renderCard();
    expect(await screen.findByLabelText("Voice")).toHaveValue("");
  });

  it("offers browser voices when server speech is off", async () => {
    config = { stt: false, tts: false, maxTTSChars: 4000, voices: [] };
    const synth = {
      getVoices: () => [{ voiceURI: "uri-a", name: "Alice", lang: "en-GB" }, { voiceURI: "uri-b", name: "Bruno", lang: "pt-BR" }],
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      speak: vi.fn(),
      cancel: vi.fn(),
    };
    vi.stubGlobal("speechSynthesis", synth);
    renderCard();
    await waitFor(() => expect(screen.getByText(/Server speech is not configured/)).toBeInTheDocument());
    await userEvent.selectOptions(screen.getByLabelText("Voice"), "uri-b");
    expect(useVoicePrefs.getState().browserVoice).toBe("uri-b");
    expect(screen.getByRole("option", { name: "Alice (en-GB)" })).toBeInTheDocument();
  });

  it("shows nothing when no speech is available at all", async () => {
    config = { stt: false, tts: false, maxTTSChars: 4000, voices: [] };
    const { container } = renderCard();
    await new Promise((r) => setTimeout(r, 30));
    expect(container).toBeEmptyDOMElement();
  });
});
