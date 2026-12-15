import { create } from "zustand";

export type LinkState = "connecting" | "live" | "offline";

interface ConnectionState {
  link: LinkState;
  serverVersion?: string;
  set: (s: Partial<Omit<ConnectionState, "set">>) => void;
}

export const useConnection = create<ConnectionState>((set) => ({
  link: "connecting",
  set: (s) => set(s),
}));
