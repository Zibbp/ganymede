import { ArchiveStatus, isArchiveActive } from "@/app/util/archiveStatus";
import { Video, VideoPlayer as VideoJsPlayer, usePlayer as useVodPlayer } from '@videojs/react/video';
import { GanymedeLivePlayer as LiveVideoJsPlayer, useGanymedeLivePlayer as useLivePlayer } from './livePlayer';
import { HlsJsVideo } from '@videojs/react/media/hlsjs-video';
import { GoogleCast } from '@videojs/react/extensions/google-cast';
import { I18nProvider } from '@videojs/react/i18n';
import { VideoSkin } from '@/components/videojs/video/skin';
import { LiveVideoSkin } from '@/components/videojs/live-video/skin';
import { Video as VideoType, VideoType as GanymedeVideoType } from '@/app/hooks/useVideos';
import classes from "./Player.module.css"
import type { CSSProperties } from 'react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useMounted } from '@/app/hooks/useMounted';
import { useCredentialedVtt } from '@/app/hooks/useCredentialedVtt';
import { env, envBool } from '@/app/lib/runtimeEnv';
import dayjs from 'dayjs';
import { useLocale, useTranslations } from 'next-intl';
import { ActionIcon, FloatingWindow } from '@mantine/core';
import { IconPin, IconPinnedOff } from '@tabler/icons-react';
import { mediaSrc, usesBackendMediaCredentials } from '@/app/util/util';
import { extractVideoNoteTimestamps } from '@/app/util/videoNotes';
import { PlaybackStatus, useFetchPlaybackForVideo, useSetPlaybackProgressForVideo, useStartPlaybackForVideo, useUpdatePlaybackProgressForVideo } from '@/app/hooks/usePlayback';
import { useAxiosPrivate } from '@/app/hooks/useAxios';
import useAuthStore from '@/app/store/useAuthStore';
import { useSearchParams } from 'next/navigation';
import VideoEventBus from '@/app/util/VideoEventBus';
import VideoPlayerTheaterModeIcon from './PlayerTheaterModeIcon';
import useSettingsStore from '@/app/store/useSettingsStore';
import useTheaterModeStore from '@/app/store/useTheaterModeStore';
import VideoPlayerHideChatIcon from './PlayerHideChatIcon';
import VideoPlayerAbsoluteTimeIcon from './PlayerAbsoluteTimeIcon';
import type { GanymedePlayerRef } from './ganymedePlayerRef';

interface Params {
  video: VideoType;
  ref: GanymedePlayerRef;
}

const AbsoluteTimePopup = ({ startedAt, currentTime }: { startedAt: string | Date; currentTime: number }) => {
  const t = useTranslations('VideoComponents');
  const pinnedPosition = useSettingsStore((state) => state.absoluteTimePinnedPosition);
  const setPinnedPosition = useSettingsStore((state) => state.setAbsoluteTimePinnedPosition);
  const pinned = pinnedPosition !== null;
  // Keep the initial position stable so pinning/unpinning does not move the popup.
  const [initialPosition] = useState(() => pinnedPosition ?? { top: 80, left: 16 });
  const popupRef = useRef<HTMLDivElement>(null);

  const togglePinned = () => {
    if (pinned) {
      setPinnedPosition(null);
    } else if (popupRef.current) {
      const { top, left } = popupRef.current.getBoundingClientRect();
      setPinnedPosition({ top, left });
    }
  };
  const [portalTarget, setPortalTarget] = useState<HTMLElement | undefined>(undefined);

  useEffect(() => {
    const updatePortalTarget = () => {
      setPortalTarget(document.fullscreenElement as HTMLElement | null ?? undefined);
    };
    updatePortalTarget();
    document.addEventListener('fullscreenchange', updatePortalTarget);
    return () => document.removeEventListener('fullscreenchange', updatePortalTarget);
  }, []);

  const flooredCurrentTime = Math.floor(currentTime);
  const absoluteTime = useMemo(
    () => dayjs(startedAt).add(flooredCurrentTime, 'second'),
    [startedAt, flooredCurrentTime],
  );

  return (
    <FloatingWindow
      ref={popupRef}
      radius="sm"
      py={4}
      px={8}
      bg={pinned ? 'transparent' : 'rgba(0, 0, 0, 0.7)'}
      c="white"
      enabled={!pinned}
      excludeDragHandleSelector="button"
      initialPosition={initialPosition}
      constrainToViewport
      className={classes.absoluteTimePopup}
      data-pinned={pinned || undefined}
      portalProps={{ target: portalTarget }}
      role="dialog"
      aria-label={t('absoluteTime')}
    >
      <span className={classes.absoluteTimeText}>{absoluteTime.format('YYYY-MM-DD HH:mm:ss')}</span>
      <ActionIcon
        className={classes.absoluteTimePin}
        variant="subtle"
        color="gray"
        size="sm"
        aria-label={t(pinned ? 'unpinAbsoluteTime' : 'pinAbsoluteTime')}
        title={t(pinned ? 'unpinAbsoluteTime' : 'pinAbsoluteTime')}
        aria-pressed={pinned}
        onClick={togglePinned}
      >
        {pinned ? <IconPinnedOff size={16} /> : <IconPin size={16} />}
      </ActionIcon>
    </FloatingWindow>
  );
};

// Preset `usePlayer` hooks are typed, but TS resolves the selector state as
// `unknown` under the repo toolchain; narrow at the selection site.
// Absolute time only needs whole seconds, so render once per second.
const selectWholeSecond = (state: unknown): number => {
  const currentTime = (state as { currentTime?: number }).currentTime;
  return typeof currentTime === 'number' && Number.isFinite(currentTime) ? Math.floor(currentTime) : 0;
};

const AbsoluteTimeDisplay = ({ startedAt }: { startedAt: string | Date }) => {
  const currentSecond = useVodPlayer(selectWholeSecond);
  return <AbsoluteTimePopup startedAt={startedAt} currentTime={currentSecond} />;
};

const LiveAbsoluteTimeDisplay = ({ startedAt }: { startedAt: string | Date }) => {
  const currentSecond = useLivePlayer(selectWholeSecond);
  return <AbsoluteTimePopup startedAt={startedAt} currentTime={currentSecond} />;
};

// Return to 1x at the live edge so playback does not fall behind.
const LiveCatchUpSpeedReset = () => {
  const caughtUpWhileFast = useLivePlayer((s) => {
    const { currentTime, liveEdgeStart, playbackRate, seekable } = s as unknown as {
      currentTime: number;
      liveEdgeStart: number;
      playbackRate: number;
      seekable?: ReadonlyArray<readonly [number, number]>;
    };
    if (!Number.isFinite(playbackRate) || playbackRate <= 0 || playbackRate === 1) return false;
    if (Number.isFinite(liveEdgeStart)) return currentTime >= liveEdgeStart;
    // Fall back to the last 10 seconds.
    const lastRange = seekable && seekable.length > 0 ? seekable[seekable.length - 1] : undefined;
    const recordingEnd = lastRange ? lastRange[1] : Number.NaN;
    return Number.isFinite(recordingEnd) && currentTime >= recordingEnd - 10;
  });
  const setPlaybackRate = useLivePlayer(
    (s) => (s as unknown as { setPlaybackRate: (rate: number) => void }).setPlaybackRate,
  );

  useEffect(() => {
    if (caughtUpWhileFast) setPlaybackRate(1);
  }, [caughtUpWhileFast, setPlaybackRate]);

  return null;
};

const PlayerCustomControls = ({ showChatControl }: { showChatControl: boolean }) => {
  return (
    <>
      <VideoPlayerTheaterModeIcon />
      <VideoPlayerAbsoluteTimeIcon />
      {showChatControl && <VideoPlayerHideChatIcon />}
    </>
  );
};

const VideoPlayer = ({ video, ref }: Params) => {
  const searchParams = useSearchParams()
  const locale = useLocale();

  const isLoggedIn = useAuthStore(state => state.isLoggedIn);

  const player = ref;
  const hasStartedPlayback = useRef(false);
  const hasInitializedPlaybackTime = useRef(false);
  const pendingResumeTime = useRef<number | null>(null);
  const mounted = useMounted();

  const updatePlaybackProgressMutation = useUpdatePlaybackProgressForVideo()
  const setPlaybackProgressMutation = useSetPlaybackProgressForVideo()

  const videoTheaterMode = useTheaterModeStore((state) => state.active);
  const showAbsoluteTime = useSettingsStore((state) => state.showAbsoluteTime);
  // video_start_at is the wall-clock time of video second 0 for live
  // archives, resolved to match the chat sync; falls back to created_at.
  const startedAt = video.type === GanymedeVideoType.Live
    ? (video.video_start_at || video.created_at)
    : video.streamed_at;
  const autoplayVideo = useSettingsStore((state) => state.autoplayVideo);

  const axiosPrivate = useAxiosPrivate();
  // get playback data
  const { data: playbackData } = useFetchPlaybackForVideo(axiosPrivate, video.id, {
    refetchOnMount: "always",
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    retry: false,
    enabled: (isLoggedIn)
  })

  // start playback
  const startPlaybackMutation = useStartPlaybackForVideo(axiosPrivate, video.id)
  useEffect(() => {
    if (isLoggedIn && !hasStartedPlayback.current) {
      startPlaybackMutation.mutate();
      hasStartedPlayback.current = true;
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const isHls = isArchiveActive(video.status) || video.video_path.endsWith("m3u8");
  const requiresMediaCredentials =
    isArchiveActive(video.status) ||
    envBool("NEXT_PUBLIC_REQUIRE_LOGIN") ||
    envBool("NEXT_PUBLIC_FORCE_LOGIN");

  const videoSrc = useMemo(() => {
    // Allow for processing videos to be played via HLS from the temp directory if enabled
    if (isArchiveActive(video.status)) {
      return `${mediaSrc(video.tmp_video_hls_path)}/${video.ext_stream_id || video.ext_id}-video.m3u8`;
    }
    return mediaSrc(video.video_path);
  }, [video.status, video.tmp_video_hls_path, video.ext_stream_id, video.ext_id, video.video_path]);

  const videoPoster = useMemo(() => {
    if (video.thumbnail_path) {
      return mediaSrc(video.thumbnail_path);
    }
    return "";
  }, [video.thumbnail_path]);

  const chapterSrc = useMemo(() => {
    if (video.status !== ArchiveStatus.Completed) return undefined;
    return `${(env('NEXT_PUBLIC_API_URL') ?? '')}/api/v1/chapter/video/${video.id}/webvtt`;
  }, [video.status, video.id]);

  // thumbnails URL only when not processing
  const thumbnailsSrc = useMemo(() => {
    if (video.status !== ArchiveStatus.Completed) return undefined;
    return `${(env('NEXT_PUBLIC_API_URL') ?? '')}/api/v1/vod/${video.id}/thumbnails/vtt`;
  }, [video.status, video.id]);

  const chapterVttUrl = useCredentialedVtt(chapterSrc);
  const thumbnailsVttUrl = useCredentialedVtt(thumbnailsSrc, true);

  const noteBookmarks = useMemo(
    () => extractVideoNoteTimestamps(video.notes, video.id),
    [video.notes, video.id],
  );

  // Resolve the resume target once server playback or ?t= is known.
  useEffect(() => {
    if (hasInitializedPlaybackTime.current) return;
    if (pendingResumeTime.current !== null) return;
    if (playbackData && playbackData.time != null) {
      // Resume from server-side playback progress.
      pendingResumeTime.current = playbackData.time;
    } else {
      // Check if time is set in the url
      const time = searchParams.get("t");
      if (time !== null) {
        const parsed = parseInt(time, 10);
        if (Number.isFinite(parsed)) {
          pendingResumeTime.current = parsed;
        }
      }
    }
  }, [playbackData, searchParams]);

  const applyPendingResume = useCallback(() => {
    const el = player.current;
    if (!el) return;
    if (hasInitializedPlaybackTime.current) return;
    if (pendingResumeTime.current === null) return;
    try {
      el.currentTime = pendingResumeTime.current;
    } catch {
      return;
    }
    hasInitializedPlaybackTime.current = true;
  }, [player]);

  const applyStoredVolume = useCallback(() => {
    const el = player.current;
    if (!el) return;
    try {
      const localVolume = localStorage.getItem("ganymede-volume");
      if (localVolume !== null) {
        const parsed = parseFloat(localVolume);
        if (Number.isFinite(parsed)) {
          el.volume = Math.min(1, Math.max(0, parsed));
        }
      }
    } catch {
      // localStorage may be unavailable; keep element default.
    }
  }, [player]);

  const handleVolumeChange = useCallback(() => {
    const el = player.current;
    if (!el) return;
    const volume = el.volume;
    if (volume !== 1) {
      try {
        localStorage.setItem("ganymede-volume", volume.toString());
      } catch {
        // Ignore storage errors.
      }
    }
  }, [player]);

  const handleMediaReady = useCallback(() => {
    applyStoredVolume();
    applyPendingResume();
  }, [applyStoredVolume, applyPendingResume]);

  // Retry resume once the element exists and the target is known.
  useEffect(() => {
    if (!mounted) return;
    if (hasInitializedPlaybackTime.current) return;
    if (pendingResumeTime.current === null) return;
    applyPendingResume();
  }, [mounted, playbackData, videoSrc, applyPendingResume]);


  // Read the current video and mutation callbacks without restarting the timer on every render.
  const reportPlaybackProgress = useRef<(() => boolean) | null>(null);
  useEffect(() => {
    reportPlaybackProgress.current = () => {
      if (!player.current || player.current.paused) return false;
      const playerTimeInt = Math.floor(player.current.currentTime);
      if (playerTimeInt === 0) return false;

      updatePlaybackProgressMutation.mutate({
        axiosPrivate,
        videoId: video.id,
        time: playerTimeInt,
      });

      if (video.status === ArchiveStatus.Completed && playerTimeInt / video.duration >= 0.98) {
        setPlaybackProgressMutation.mutate({
          axiosPrivate,
          videoId: video.id,
          status: PlaybackStatus.Finished,
        });
        return true;
      }
      return false;
    };
  }, [player, video, axiosPrivate, updatePlaybackProgressMutation, setPlaybackProgressMutation]);

  // Playback progress reporting
  useEffect(() => {
    if (!isLoggedIn) return;
    const playbackInterval = setInterval(() => {
      if (reportPlaybackProgress.current?.()) clearInterval(playbackInterval);
    }, 10000);
    return () => clearInterval(playbackInterval);
  }, [isLoggedIn, video.id, video.status]);

  // Fast tick for chat player - set player information in bus
  useEffect(() => {
    const ticketInterval = setInterval(() => {
      if (player.current == null) return;

      let time = player.current.currentTime
      // Clip chats are offset with the position of the clip in the VOD
      // Append the offset to the current player time to account for this
      if (video.type == GanymedeVideoType.Clip && video.clip_vod_offset) {
        time = time + video.clip_vod_offset
      };

      VideoEventBus.setData({
        isPaused: player.current.paused,
        isPlaying: !player.current.paused,
        time: time
      })
    }, 100);
    return () => {
      clearInterval(ticketInterval);
    };
  }, [player, video.clip_vod_offset, video.type]);

  // Pause on link clicks so player updates do not delay navigation.
  useEffect(() => {
    const pauseWhenLeavingPage = (event: MouseEvent) => {
      if (event.defaultPrevented || event.button !== 0) return;
      if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
      const anchor = event.target instanceof Element ? event.target.closest('a[href]') : null;
      if (!(anchor instanceof HTMLAnchorElement)) return;
      if ((anchor.target && anchor.target !== '_self') || anchor.hasAttribute('download')) return;
      const url = new URL(anchor.href, window.location.href);
      if (url.origin !== window.location.origin || url.pathname === window.location.pathname) return;
      player.current?.pause();
    };
    document.addEventListener('click', pauseWhenLeavingPage, true);
    return () => document.removeEventListener('click', pauseWhenLeavingPage, true);
  }, [player]);

  const skinStyle = {
    '--media-accent-color': 'var(--mantine-color-violet-6)',
    '--media-object-fit': 'contain',
    '--media-border-radius': '0',
    '--media-video-border-radius': '0',
  } as CSSProperties;

  // Avoid SSR mismatch: Video.js media engines need the browser.
  if (!mounted) {
    return (
      <div
        className={
          videoTheaterMode
            ? classes.mediaPlayerTheaterMode
            : classes.mediaPlayer
        }
      />
    );
  }

  const mediaProps = {
    ref: player,
    src: videoSrc,
    crossOrigin: (requiresMediaCredentials && usesBackendMediaCredentials(videoSrc)
      ? "use-credentials"
      : "anonymous") as "use-credentials" | "anonymous",
    playsInline: true,
    autoPlay: autoplayVideo,
    preload: "auto" as const,
    onLoadedMetadata: handleMediaReady,
    onCanPlay: handleMediaReady,
    onVolumeChange: handleVolumeChange,
  };

  return (
    <div className={classes.playerWrapper}>
      {isArchiveActive(video.status) ? (
        <LiveVideoJsPlayer title={video.title} poster={videoPoster}>
          <I18nProvider locale={locale}>
            <LiveVideoSkin
              className={
                videoTheaterMode
                  ? classes.mediaPlayerTheaterMode
                  : classes.mediaPlayer
              }
              style={skinStyle}
              customControls={<PlayerCustomControls showChatControl={false} />}
            >
              <HlsJsVideo {...mediaProps} />
              <GoogleCast title={video.title} poster={videoPoster} />
            </LiveVideoSkin>
            {showAbsoluteTime && <LiveAbsoluteTimeDisplay startedAt={startedAt} />}
            <LiveCatchUpSpeedReset />
          </I18nProvider>
        </LiveVideoJsPlayer>
      ) : (
        <VideoJsPlayer title={video.title} poster={videoPoster}>
          <I18nProvider locale={locale}>
            <VideoSkin
              className={
                videoTheaterMode
                  ? classes.mediaPlayerTheaterMode
                  : classes.mediaPlayer
              }
              style={skinStyle}
              bookmarks={noteBookmarks}
              customControls={<PlayerCustomControls showChatControl={video.status === ArchiveStatus.Completed && !!video.chat_path} />}
            >
              {isHls ? (
                <HlsJsVideo {...mediaProps}>
                  {chapterVttUrl && (
                    <track kind="chapters" src={chapterVttUrl} default />
                  )}
                  {thumbnailsVttUrl && (
                    <track kind="metadata" label="thumbnails" src={thumbnailsVttUrl} default />
                  )}
                </HlsJsVideo>
              ) : (
                <Video {...mediaProps}>
                  {chapterVttUrl && (
                    <track kind="chapters" src={chapterVttUrl} default />
                  )}
                  {thumbnailsVttUrl && (
                    <track kind="metadata" label="thumbnails" src={thumbnailsVttUrl} default />
                  )}
                </Video>
              )}
              <GoogleCast title={video.title} poster={videoPoster} />
            </VideoSkin>
            {showAbsoluteTime && <AbsoluteTimeDisplay startedAt={startedAt} />}
          </I18nProvider>
        </VideoJsPlayer>
      )}
    </div>
  );
}

export default VideoPlayer;
