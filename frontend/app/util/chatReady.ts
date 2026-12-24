export const isChatDataReady = (
  chatEmotes: readonly unknown[] | null | undefined,
  chatBadges: readonly unknown[] | null | undefined,
  emotesError: unknown,
  badgesError: unknown,
) =>
  chatEmotes != null &&
  chatBadges != null &&
  !emotesError &&
  !badgesError;
