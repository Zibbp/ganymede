import { create } from "zustand";
import { persist } from "zustand/middleware";

interface SettingsState {
  videoLimit: number;
  adminItemsPerPage: number;
  chatPlaybackSmoothScroll: boolean;
  chatOnLeft: boolean;
  videoTheaterMode: boolean;
  hideChat: boolean;
  showChatHistogram: boolean;
  showProcessingVideosInRecentlyArchived: boolean;
  showAbsoluteTime: boolean;
  absoluteTimePinnedPosition: { top: number; left: number } | null;
  showChatTimestamps: boolean;
  autoplayVideo: boolean;
  setVideoLimit: (limit: number) => void;
  setAdminItemsPerPage: (limit: number) => void;
  setChatPlaybackSmoothScroll: (smooth: boolean) => void;
  setChatOnLeft: (show: boolean) => void;
  setVideoTheaterMode: (theaterMode: boolean) => void;
  setHideChat: (hide: boolean) => void;
  setShowChatHistogram: (show: boolean) => void;
  setShowProcessingVideosInRecentlyArchived: (show: boolean) => void;
  setShowAbsoluteTime: (show: boolean) => void;
  setAbsoluteTimePinnedPosition: (position: { top: number; left: number } | null) => void;
  setShowChatTimestamps: (show: boolean) => void;
  setAutoplayVideo: (autoplayVideo: boolean) => void;
}

// Create the store with persist middleware
const useSettingsStore = create<SettingsState>()(
  persist(
    (set) => ({
      // Initial state
      videoLimit: 24,
      adminItemsPerPage: 20,
      chatPlaybackSmoothScroll: false,
      chatOnLeft: false,
      videoTheaterMode: false,
      hideChat: false,
      showChatHistogram: true,
      showProcessingVideosInRecentlyArchived: true,
      showAbsoluteTime: false,
      absoluteTimePinnedPosition: null,
      showChatTimestamps: false,
      autoplayVideo: false,

      setVideoLimit: (limit: number) => set({ videoLimit: limit }),

      setAdminItemsPerPage: (limit: number) =>
        set({ adminItemsPerPage: limit }),

      setChatPlaybackSmoothScroll: (smooth: boolean) =>
        set({ chatPlaybackSmoothScroll: smooth }),

      setChatOnLeft: (show: boolean) => set({ chatOnLeft: show }),

      setVideoTheaterMode: (theaterMode: boolean) =>
        set({ videoTheaterMode: theaterMode }),

      setHideChat: (hide: boolean) => set({ hideChat: hide }),

      setShowChatHistogram: (show: boolean) => set({ showChatHistogram: show }),

      setShowProcessingVideosInRecentlyArchived: (show: boolean) =>
        set({ showProcessingVideosInRecentlyArchived: show }),

      setShowAbsoluteTime: (show: boolean) => set({ showAbsoluteTime: show }),

      setAbsoluteTimePinnedPosition: (position) =>
        set({ absoluteTimePinnedPosition: position }),

      setShowChatTimestamps: (show: boolean) =>
        set({ showChatTimestamps: show }),

      setAutoplayVideo: (autoplayVideo: boolean) =>
        set({ autoplayVideo }),
    }),
    {
      name: "settings-storage",
      skipHydration: true,
      partialize: (state) => ({
        videoLimit: state.videoLimit,
        adminItemsPerPage: state.adminItemsPerPage,
        chatPlaybackSmoothScroll: state.chatPlaybackSmoothScroll,
        chatOnLeft: state.chatOnLeft,
        videoTheaterMode: state.videoTheaterMode,
        showChatHistogram: state.showChatHistogram,
        showProcessingVideosInRecentlyArchived:
          state.showProcessingVideosInRecentlyArchived,
        hideChat: state.hideChat,
        showAbsoluteTime: state.showAbsoluteTime,
        absoluteTimePinnedPosition: state.absoluteTimePinnedPosition,
        showChatTimestamps: state.showChatTimestamps,
        autoplayVideo: state.autoplayVideo,
      }),
    },
  ),
);

export default useSettingsStore;
