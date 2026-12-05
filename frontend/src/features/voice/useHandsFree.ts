import { useCallback, useEffect, useRef, useState } from "react";
import type { Listener, ListenerHandlers } from "./listener";

export type HandsFreePhase = "off" | "listening" | "thinking" | "speaking";

export interface HandsFreeOptions {
  /** Builds a listener wired to the given handlers; null = not supported. */
  createListener: (h: ListenerHandlers) => Listener | null;
  /** Sends the spoken text as a chat message. */
  send: (text: string) => void;
  status: "idle" | "running" | "error" | string;
  /** Text of the latest assistant message (read at idle after a send). */
  lastAssistantText: string;
  lastAssistantId: string | null;
  speak: (id: string, text: string) => Promise<void>;
  stopSpeaking: () => void;
  /** Words an interruption must contain before it cuts off speech. */
  minInterruptWords?: number;
}

// useHandsFree runs the loop: listen → send → wait for the reply → read it
// aloud → listen again. Speaking over the reply interrupts it. It never
// listens while disabled and releases the microphone on disable/unmount.
export function useHandsFree(o: HandsFreeOptions) {
  const [phase, setPhase] = useState<HandsFreePhase>("off");
  const [error, setError] = useState<string | null>(null);
  const phaseRef = useRef<HandsFreePhase>("off");
  const listenerRef = useRef<Listener | null>(null);
  const armed = useRef(false);
  const sawRunning = useRef(false);
  const optsRef = useRef(o);
  useEffect(() => { optsRef.current = o; });

  const go = useCallback((p: HandsFreePhase) => {
    phaseRef.current = p;
    setPhase(p);
  }, []);

  const disable = useCallback(() => {
    listenerRef.current?.stop();
    listenerRef.current = null;
    armed.current = false;
    sawRunning.current = false;
    optsRef.current.stopSpeaking();
    go("off");
  }, [go]);

  const enable = useCallback(async () => {
    if (listenerRef.current) return;
    setError(null);
    const listener = optsRef.current.createListener({
      onSpeech: (partial) => {
        if (phaseRef.current !== "speaking") return;
        const min = optsRef.current.minInterruptWords ?? 1;
        if (partial && partial.split(/\s+/).filter(Boolean).length < min) return;
        optsRef.current.stopSpeaking();
        go("listening");
      },
      onUtterance: (text) => {
        const t = text.trim();
        if (!t || phaseRef.current === "thinking" || phaseRef.current === "off") return;
        optsRef.current.stopSpeaking();
        armed.current = true;
        sawRunning.current = false;
        go("thinking");
        optsRef.current.send(t);
      },
      onError: (msg) => {
        setError(msg);
        listenerRef.current?.stop();
        listenerRef.current = null;
        armed.current = false;
        optsRef.current.stopSpeaking();
        go("off");
      },
    });
    if (!listener) {
      setError("Voice input is not supported in this browser.");
      return;
    }
    listenerRef.current = listener;
    go("listening");
    await listener.start();
  }, [go]);

  // Reply finished → read it, then go back to listening.
  useEffect(() => {
    if (phaseRef.current !== "thinking" || !armed.current) return;
    if (o.status === "running") {
      sawRunning.current = true;
      return;
    }
    if (!sawRunning.current) return;
    armed.current = false;
    const text = o.lastAssistantText.trim();
    const id = o.lastAssistantId;
    if (o.status === "error" || !text || !id) {
      go("listening");
      return;
    }
    go("speaking");
    void optsRef.current.speak(id, text).then(() => {
      if (phaseRef.current === "speaking") go("listening");
    });
  }, [o.status, o.lastAssistantText, o.lastAssistantId, go]);

  useEffect(() => () => {
    listenerRef.current?.stop();
    listenerRef.current = null;
    optsRef.current.stopSpeaking();
  }, []);

  return { phase, active: phase !== "off", error, enable, disable };
}
