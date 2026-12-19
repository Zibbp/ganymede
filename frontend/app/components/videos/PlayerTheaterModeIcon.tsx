import { IconMaximize } from "@tabler/icons-react";
import useTheaterModeStore from "@/app/store/useTheaterModeStore";
import { useTranslations } from "next-intl";
import { ButtonTooltip } from "@/components/videojs/ui/button-tooltip";
import { Button } from "@/components/videojs/ui/button";

const VideoPlayerTheaterModeIcon = () => {
  const t = useTranslations("VideoComponents")
  const setTheaterModeActive = useTheaterModeStore((state) => state.setActive);
  const videoTheaterMode = useTheaterModeStore((state) => state.active);

  const toggleTheaterMode = () => {
    setTheaterModeActive(!videoTheaterMode)
  };
  return (
    <ButtonTooltip label={t('theaterModeIconTooltip')} side="top">
      <Button
        type="button"
        onClick={toggleTheaterMode}
        aria-label={t('theaterModeIconTooltip')}
        aria-pressed={videoTheaterMode}
      >
        <IconMaximize className="media-button-icon" />
      </Button>
    </ButtonTooltip>
  );
}

export default VideoPlayerTheaterModeIcon;
