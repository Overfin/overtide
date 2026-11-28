// What the API sends for adding: the Adding page, the destinations and the
// adding settings.

/** AddedTitle is a title Overtide added, or a wish it asked for. */
export interface AddedTitle {
  serviceId: string;
  key: string;
  kind: 'movie' | 'series';
  name: string;
  year?: number;
  arrId: number;
  ours: boolean;
  wish?: boolean;
  /** seasons: only these were wanted (a wish for a series already there). */
  seasons?: number[];
  state: 'in progress' | 'not out' | 'complete' | 'not found' | 'kept' | 'removed' | 'gone';
  have: number;
  wanted: number;
  downloading?: boolean;
  releaseAt?: string;
  addedAt: string;
  progressAt: string;
  doneAt?: string;
  why?: string;
}

/** NextRow is a title still to come; holding, why it isn't added now. */
export interface NextRow {
  /** id names it for skipping. */
  id: string;
  name: string;
  kind: 'movie' | 'series';
  wish: boolean;
  holding?: string;
}

/** Skipped is a title the operator skipped, until undone. */
export interface Skipped {
  id: string;
  name: string;
  kind: 'movie' | 'series';
  wish: boolean;
  at: string;
}

export interface AddingDay {
  root: string;
  titles: number;
  titlesPerDay: number;
  shared: boolean;
}

export interface AddingPage {
  mode: string;
  lastRun?: string;
  lastError?: string;
  inProgress: AddedTitle[];
  next: NextRow[];
  done: AddedTitle[];
  skipped: Skipped[];
  seriesAtOnce: number;
  seriesInProgress: number;
  running: boolean;
  nextRun?: string;
  days: AddingDay[];
}

export interface Destination {
  index: number;
  for: string;
  service: string;
  rootFolder: string;
  profileName: string;
}

export interface Choice {
  value: string;
  label: string;
}

export interface DestinationChoices {
  category: string;
  folder: string;
  profile: string;
}

export interface DestinationOptions {
  categories: Choice[];
  folders: Choice[];
  profiles: Choice[];
  unreachable: string[];
  current?: DestinationChoices;
}

export interface AddingSettings {
  mode: string;
  titlesPerDay: number;
  seriesAtOnce: number;
  destinations: Destination[];
}

/** WaitingFile is a file of a blocked download nothing settles, and why. */
export interface WaitingFile {
  path: string;
  why: string;
}

/** WaitingImport is a download Radarr or Sonarr blocked that waits. */
export interface WaitingImport {
  serviceId: string;
  downloadId: string;
  kind: 'movie' | 'series';
  /** name: the series' or film's; release: the download's. */
  name: string;
  release: string;
  firstSeen: string;
  files: WaitingFile[];
  /** In dry run, what would be imported. */
  wouldImport?: string[];
  /** The torrent client doesn't have it: none of its files is imported. */
  notInClient?: boolean;
  /** You said something already; the next run does it. */
  chosen?: boolean;
}

export interface Imports {
  mode: string;
  downloads: WaitingImport[];
  lastRun?: string;
  lastError?: string;
  imported: number;
}

export interface EpisodeOption {
  id: number;
  season: number;
  episode: number;
  title: string;
  /** translated: TMDB's name in the server's language. */
  translated?: string;
  airDate?: string;
  /** runtime: TMDB's, in minutes. */
  runtime?: number;
}

/** Meaning is what a file's number means in one order. */
export interface Meaning {
  order: string;
  season: number;
  episode: number;
  title?: string;
  translated?: string;
  airDate?: string;
  runtime?: number;
  missing?: boolean;
}

export interface FileFacts {
  /** seconds: how long the file lasts, absent when it can't be read. */
  seconds?: number;
  meanings: Meaning[];
}

export interface ImportOptions {
  episodes: EpisodeOption[];
  guesses: Record<string, number[]>;
  files: Record<string, FileFacts>;
}
