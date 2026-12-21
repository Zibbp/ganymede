import { create } from "zustand";

interface TheaterModeState {
  active: boolean;
  setActive: (active: boolean) => void;
}

// Transient UI state for the mounted video player.
const useTheaterModeStore = create<TheaterModeState>((set) => ({
  active: false,
  setActive: (active) =>
    set((state) => (state.active === active ? state : { active })),
}));

export default useTheaterModeStore;
