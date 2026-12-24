"use client"
import { ArchiveStatus, isArchiveActive } from "@/app/util/archiveStatus";
import { useFetchVideo, useGetVideoClips, VideoType } from "@/app/hooks/useVideos";
import React, { useCallback, useEffect, useRef, useState } from "react";
import classes from "./VideoPage.module.css"
import { Box, Container, useMantineTheme } from "@mantine/core";
import RecordingNotice from "@/app/components/videos/RecordingNotice";
import VideoPlayer from "@/app/components/videos/Player";
import VideoTitleBar from "@/app/components/videos/TitleBar";
import ChatPlayer from "@/app/components/videos/ChatPlayer";
import GanymedeLoadingText from "@/app/components/utils/GanymedeLoadingText";
import useSettingsStore from "@/app/store/useSettingsStore";
import useTheaterModeStore from "@/app/store/useTheaterModeStore";
import { useFullscreenDocument, useMediaQuery } from "@mantine/hooks";
import { env } from "@/app/lib/runtimeEnv";
import VideoLoginRequired from "@/app/components/videos/LoginRequired";
import useAuthStore from "@/app/store/useAuthStore";
import VideoPageClips from "@/app/components/videos/VideoClips";
import VideoChatHistogram from "@/app/components/videos/ChatHistogram";
import VideoNotes from "@/app/components/videos/VideoNotes";
import { useTranslations } from "next-intl";

interface Params {
  id: string;
}

type NotesDraft = {
  videoId: string;
  value: string;
};

const VideoPage = ({ params }: { params: Promise<Params> }) => {
  const theme = useMantineTheme()
  const { id } = React.use(params);
  const { isLoggedIn } = useAuthStore()
  const player = useRef<HTMLVideoElement>(null);
  const [notesPanelOpen, setNotesPanelOpen] = useState(false);
  const [notesDraft, setNotesDraft] = useState<NotesDraft | null>(null);
  const isMobile = useMediaQuery(`(max-width: ${theme.breakpoints.sm})`);

  const t = useTranslations("VideoPage");

  const theaterModeActive = useTheaterModeStore((state) => state.active);
  const setTheaterModeActive = useTheaterModeStore((state) => state.setActive);
  const hideChat = useSettingsStore((state) => state.hideChat);
  const showChatHistogram = useSettingsStore((state) => state.showChatHistogram);
  const chatOnLeft = useSettingsStore((state) => state.chatOnLeft);
  const { fullscreen } = useFullscreenDocument();

  const { data, isPending, isError } = useFetchVideo({ id, with_channel: true, with_chapters: true, with_muted_segments: true })

  // need to fetch clips here to dynamically render the clips section
  const { data: videoClips, isPending: videoClipsPending, isError: videoClipsError } = useGetVideoClips(id)

  const openNotesPanel = useCallback(() => {
    setNotesPanelOpen(true);
    requestAnimationFrame(() => {
      window.scrollTo({ top: 0, behavior: "smooth" });
    });
  }, []);

  useEffect(() => {
    document.title = `${data?.title}`;
  }, [data?.title]);

  // check if login is required
  const isLoginRequired = () => {
    if (
      (env('NEXT_PUBLIC_REQUIRE_LOGIN') == "true" ||
        env('NEXT_PUBLIC_FORCE_LOGIN') == "true") &&
      !isLoggedIn
    ) {
      return true
    }
    return false
  }

  const isRecordingWithoutPreview =
    !isPending && !isError && !!data &&
    isArchiveActive(data.status) && !data.live_preview_available;
  const canShowPlayer =
    !isPending && !isError && !!data &&
    !isLoginRequired() && !isRecordingWithoutPreview;
  const theaterModeVisible = theaterModeActive && canShowPlayer;

  useEffect(() => {
    if (!canShowPlayer) setTheaterModeActive(false);
  }, [canShowPlayer, setTheaterModeActive]);

  useEffect(() => {
    return () => setTheaterModeActive(false);
  }, [id, setTheaterModeActive]);

  if (isPending) {
    return <GanymedeLoadingText message={t('loading')} />
  }
  if (isError) {
    return <div>{t('error')}</div>
  }


  if (isLoginRequired()) {
    return <VideoLoginRequired video={data} />
  }

  const currentNotesDraft = notesDraft?.videoId === data.id
    ? notesDraft.value
    : (data.notes ?? "");
  const handleNotesDraftChange = (value: string) => {
    setNotesDraft({ videoId: data.id, value });
  };

  return (
    <div>
      {/* Player and chat section — single tree on both layouts so VideoPlayer/ChatPlayer instances persist across the breakpoint flip */}
      <Box
        className={
          isMobile
            ? classes.containerMobile
            : `${classes.container} ${chatOnLeft ? classes.containerChatOnLeft : ""}`
        }
      >
        {/* Player */}
        <div className={
          isMobile
            ? undefined
            : (!data.chat_path && !notesPanelOpen ? classes.leftColumnNoChat : classes.leftColumn)
        }>
          <div className={
            isMobile
              ? undefined
              : (theaterModeVisible || fullscreen ? classes.videoPlayerTheaterMode : classes.videoPlayer)
          }>
            {isArchiveActive(data.status) && !data.live_preview_available ? (
              <RecordingNotice video={data} />
            ) : (
              <VideoPlayer video={data} ref={player} />
            )}
          </div>
        </div>

        {/* Chat */}
        {!isMobile && notesPanelOpen ? (
          <div className={classes.rightColumn}>
            <VideoNotes
              video={data}
              playerRef={player}
              draft={currentNotesDraft}
              onDraftChange={handleNotesDraftChange}
              docked
              onClose={() => setNotesPanelOpen(false)}
            />
          </div>
        ) : data.chat_path && !hideChat && data.status === ArchiveStatus.Completed && (
          <div
            className={isMobile ? classes.chatColumnMobile : classes.rightColumn}
            style={isMobile ? undefined : { height: "auto", maxHeight: "auto" }}
          >
            <div
              className={
                isMobile
                  ? undefined
                  : (theaterModeVisible || fullscreen ? classes.chatColumnTheaterMode : classes.chatColumn)
              }
              style={isMobile ? { height: "100%" } : undefined}
            >
              <ChatPlayer video={data} playerRef={player} />
            </div>
          </div>
        )}
      </Box>

      {/* Title bar */}
      {!theaterModeVisible && (
        <VideoTitleBar
          video={data}
          onEditNotes={!isMobile ? openNotesPanel : undefined}
        />
      )}

      {/* Desktop-only sections render after the player/chat block so toggling them doesn't shift player position */}
      {!isMobile && data.status === ArchiveStatus.Completed && (
        <Container size="7xl" fluid={true} >
          {videoClipsError && (
            <div>Error loading clips</div>
          )}
          {((!videoClipsPending) && (videoClips && videoClips.length > 0)) && (
            <VideoPageClips clips={videoClips} />
          )}
        </Container>
      )}

      {(!isMobile && data.chat_path && (data.type != VideoType.Clip) && showChatHistogram && data.status === ArchiveStatus.Completed) && (
        <Container size="7xl" fluid={true} >
          <VideoChatHistogram videoId={data.id} playerRef={player} />
        </Container>
      )}

      {/* Notes live under the player (below chat histogram) and render on all layouts */}
      <Container size="7xl" fluid={true} >
        <VideoNotes
          video={data}
          playerRef={player}
          draft={currentNotesDraft}
          onDraftChange={handleNotesDraftChange}
          onEdit={!isMobile ? openNotesPanel : undefined}
        />
      </Container>

      {!isMobile && (
        <style jsx>{`
          :global(html)::-webkit-scrollbar {
            display: none;
          }
          :global(html) {
            -ms-overflow-style: none; /* IE and Edge */
            scrollbar-width: none; /* Firefox */
          }
        `}</style>
      )}
    </div>
  );
}

export default VideoPage;
