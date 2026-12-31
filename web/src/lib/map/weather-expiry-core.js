// The server leaves out weather that is too old, but only answers for stations
// heard since the last poll. The page therefore checks the date it was given.
export function weatherExpired(weather, nowMs) {
  return !!weather?.expires_at && new Date(weather.expires_at).getTime() <= nowMs;
}
