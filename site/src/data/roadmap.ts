export type MilestoneState = 'done' | 'next' | 'planned' | 'goal';

export interface Milestone {
  version: string;
  title: string;
  state: MilestoneState;
  x: number;
  y: number;
  labelBelow: boolean;
}

export const milestones: Milestone[] = [
  { version: 'v0.1', title: 'Browser, sync & SSE-C', state: 'done', x: 100, y: 104, labelBelow: false },
  { version: 'v0.2 · next', title: 'Simpler UX & transfers', state: 'next', x: 300, y: 140, labelBelow: true },
  { version: 'v0.3', title: 'Advanced encryption', state: 'planned', x: 460, y: 180, labelBelow: true },
  { version: 'v0.4', title: 'S3 administration', state: 'planned', x: 640, y: 88, labelBelow: false },
  { version: 'v0.5', title: 'Multi-cloud', state: 'planned', x: 780, y: 140, labelBelow: true },
  { version: 'v0.6', title: 'Backup & automation', state: 'planned', x: 920, y: 190, labelBelow: true },
  { version: 'v1.0', title: 'Stable on Flathub', state: 'goal', x: 1060, y: 110, labelBelow: false },
];
