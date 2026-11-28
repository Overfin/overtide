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
