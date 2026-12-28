import { useChannelFeed, useLiveStream as openLiveStream, useSession } from '../api/queries'

// The session and the console-wide facts a look's shell shows: who the viewer
// is and whether the stream is live, and the channel feed. Kept here so a
// look never reaches the API client or its hooks for them (design D2, rule 2).

export { signIn, signOut } from '@agentops/console-sdk'

/** The console session: authentication, identity and what the viewer may do. */
export function useConsoleSession() {
  return useSession()
}

/**
 * Opens the one live stream for the app's lifetime and reports whether it is
 * connected. A look's shell calls this once.
 */
export function useLiveStream(): boolean {
  return openLiveStream()
}

/** The channel's general feed: the thread-less sends no conversation holds. */
export function useGeneralFeed() {
  return useChannelFeed()
}

/**
 * The route name the general feed is opened under. Never a real
 * conversation's: a Kubernetes object name carries no `:`.
 */
export const GENERAL_FEED_NAME = 'channel:general'
