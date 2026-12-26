/* eslint-disable @next/next/no-img-element */
import { Comment, GanymedeChatMessageKind, GanymedeFormattedBadge, GanymedeFormattedMessageFragment, GanymedeFormattedMessageType } from "@/app/hooks/useChat";
import { Platform } from "@/app/hooks/useVideos";
import { durationToTime } from "@/app/util/util";
import classes from "./ChatMessage.module.css"
import { Text, Tooltip, UnstyledButton } from "@mantine/core"
import { useTranslations } from "next-intl";
import { IconBolt, IconMessageCircle, IconStar } from "@tabler/icons-react";
import { MouseEvent, useId } from "react"

interface Params {
  comment: Comment;
  platform: Platform;
  highlightAnimation?: boolean;
  showTimestamp: boolean;
  timestampSeconds: number | null;
  onTimestampClick: () => void;
  onUserNameClick?: (event: MouseEvent<HTMLButtonElement>) => void;
}

// Kick's web client renders this inline SVG when a subscriber badge has no custom image URL.
const SubscriberBadgeFallbackIcon = ({ label }: { label: string }) => {
  const gradientId = `subscriber-badge-gradient-${useId().replace(/:/g, "")}`;
  const starPath = "m10.6 2.4-.46-1.3a.15.15 0 0 0-.28 0L9.4 2.4c-1.2 3.4-3.6 5.8-7 7l-1.3.46a.15.15 0 0 0 0 .28l1.3.46c3.4 1.2 5.8 3.6 7 7l.46 1.3c.05.13.23.13.28 0l.46-1.3c1.2-3.4 3.6-5.8 7-7l1.3-.46a.15.15 0 0 0 0-.28l-1.3-.46c-3.4-1.2-5.8-3.6-7-7";
  return (
    <svg
      width="18"
      height="18"
      viewBox="0 0 20 20"
      role="img"
      aria-label={label}
    >
      <path d={starPath} fill="#000" />
      <path d={starPath} fill={`url(#${gradientId})`} />
      <defs>
        <radialGradient
          id={gradientId}
          cx="0"
          cy="0"
          r="1"
          gradientTransform="rotate(90 0 10) scale(9.29102)"
          gradientUnits="userSpaceOnUse"
        >
          <stop stopColor="#e1ff00" />
          <stop offset="1" stopColor="#2aa300" />
        </radialGradient>
      </defs>
    </svg>
  );
};

const ChatMessage = ({ comment, platform, highlightAnimation, showTimestamp, timestampSeconds, onTimestampClick, onUserNameClick }: Params) => {
  const t = useTranslations("VideoComponents");
  const hasTimestamp = timestampSeconds !== null;
  const timestampLabel = hasTimestamp ? durationToTime(Math.floor(timestampSeconds)) : "";
  const timestampActionLabel = hasTimestamp
    ? t("chatJumpToTimestamp", { timestamp: timestampLabel })
    : "";
  const messageKind = comment.ganymede_chat_message_kind ?? GanymedeChatMessageKind.Normal;
  const isEvent = messageKind === GanymedeChatMessageKind.UserNotice;
  const isFirstMessage = messageKind === GanymedeChatMessageKind.FirstMessage;
  const isHighlighted = messageKind === GanymedeChatMessageKind.Highlighted;
  const isAction = messageKind === GanymedeChatMessageKind.Action || comment.message.is_action;
  const bitsSpent = comment.message.bits_spent ?? 0;
  const eventSystemMessage = isEvent ? comment.message.user_notice_params?.system_msg?.trim() : "";
  const eventUserMessageFromParams = isEvent ? comment.message.user_notice_params?.params?.["user-message"]?.trim() : "";
  const eventUserMessageFromBody = isEvent && eventSystemMessage && comment.message.body.startsWith(eventSystemMessage)
    ? comment.message.body.slice(eventSystemMessage.length).trim()
    : "";
  const eventUserMessage = eventUserMessageFromParams || eventUserMessageFromBody;
  const rowClassName = [
    classes.chatMessage,
    !showTimestamp ? classes.chatMessageNoTimestamp : "",
    isEvent ? classes.eventMessage : "",
    isFirstMessage ? classes.firstMessage : "",
    isHighlighted ? classes.highlightedMessage : "",
    isAction ? classes.actionMessage : "",
    highlightAnimation ? classes.highlightAnimation : "",
  ].filter(Boolean).join(" ");

  const renderFormattedMessage = () => (
    comment.ganymede_formatted_message && comment.ganymede_formatted_message.map(
      (fragment: GanymedeFormattedMessageFragment, index: number) => {
        switch (fragment.type) {
          case GanymedeFormattedMessageType.Text:
            return (
              <Text key={`${comment._id}-text-${index}`} className={classes.message} span>
                {fragment.text}
              </Text>
            )
          case GanymedeFormattedMessageType.Emote: {
            const emoteName = fragment.emote?.name || fragment.text;
            // some emotes include a height, use the provided height or hardcode a standard height if not included
            if ((fragment.emote?.height ?? 0) !== 0 && (fragment.emote?.width ?? 0) !== 0) {
              return (
                <Tooltip key={`${comment._id}-emote-${index}`} label={emoteName} position="top">
                  <img
                    src={fragment.url}
                    className={classes.emoteImage}
                    height={fragment.emote?.height}
                    alt={emoteName}
                  />
                </Tooltip>
              );
            } else {
              return (
                <Tooltip key={`${comment._id}-emote-${index}`} label={emoteName} position="top">
                  <img
                    src={fragment.url}
                    className={classes.emoteImage}
                    alt={emoteName}
                    height={28}
                  />
                </Tooltip>
              );
            }
          }

        }
      }
    )
  );

  const renderBadge = (badge: GanymedeFormattedBadge) => {
    if (badge.url) {
      return (
        <Tooltip key={badge._id} label={badge.title} position="top">
          <img
            className={classes.badge}
            src={badge.url}
            height="18"
            alt={badge.title}
          />
        </Tooltip>
      );
    }
    if (platform === Platform.Kick && badge._id === "subscriber") {
      const label = t("chatSubscriberBadge");
      return (
        <Tooltip key={badge._id} label={label} position="top">
          <span className={classes.subscriberBadgeIcon}>
            <SubscriberBadgeFallbackIcon label={label} />
          </span>
        </Tooltip>
      );
    }
    if (badge.title) {
      return (
        <Tooltip key={badge._id} label={badge.title} position="top">
          <span className={classes.textBadge}>{badge.title}</span>
        </Tooltip>
      );
    }
    return null;
  };

  const usernameComponent = (
    <Text
      fw={700}
      lh={1}
      size="sm"
      style={{ color: comment.message.user_color }}
      span
    >
      {comment.commenter.display_name}
    </Text>
  );

  return (
    <div key={comment._id} className={rowClassName} data-message-id={comment._id}>
      {showTimestamp && (
        hasTimestamp ? (
          <button
            type="button"
            className={classes.timestamp}
            onClick={onTimestampClick}
            aria-label={timestampActionLabel}
            title={timestampActionLabel}
          >
            {timestampLabel}
          </button>
        ) : (
          <span className={classes.timestampPlaceholder} aria-hidden="true" />
        )
      )}
      <span className={classes.content}>
        {comment.message.reply && (
          <span className={classes.replyPreview}>
            <IconMessageCircle size={13} stroke={1.8} aria-hidden="true" />
            <Text className={classes.replyAuthor} span>
              {comment.message.reply.parent_display_name || comment.message.reply.parent_user_login}
            </Text>
            <Text className={classes.replyBody} span>
              {comment.message.reply.parent_msg_body}
            </Text>
          </span>
        )}
        {(isEvent || isFirstMessage) && (
          <span className={classes.eventLabel}>
            <IconStar size={13} stroke={1.9} aria-hidden="true" />
            {t(comment.ganymede_event_label || "chatEventGeneric")}
          </span>
        )}
        {/* badges */}
        <span>
          {comment.ganymede_formatted_badges?.map(renderBadge)}
        </span>
        {bitsSpent > 0 && (
          <span className={classes.bitsLabel}>
            <IconBolt size={12} stroke={2} aria-hidden="true" />
            {bitsSpent.toLocaleString()} bits
          </span>
        )}
        {/* username */}
        {
          onUserNameClick ? (
            <UnstyledButton onClick={onUserNameClick} type="button">
              {usernameComponent}
            </UnstyledButton>
          ) : (
            usernameComponent
          )
        }
        <Text className={classes.message} span>
          {isAction ? " " : ": "}
        </Text>
        {/* message */}
        {isEvent && eventSystemMessage ? (
          <span className={classes.eventBody}>
            <Text className={classes.eventSystemMessage} span>
              {eventSystemMessage}
            </Text>
            {eventUserMessage && (
              <Text className={classes.eventUserMessage} span>
                {eventUserMessage}
              </Text>
            )}
          </span>
        ) : (
          renderFormattedMessage()
        )}
      </span>

    </div>
  );
}

export default ChatMessage;
