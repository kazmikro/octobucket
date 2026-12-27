export interface Pledge {
  title: string;
  text: string;
}

export const pledges: Pledge[] = [
  {
    title: 'Delete without showing you',
    text: 'No sync without a fresh dry run, and never more deletions than it listed.',
  },
  {
    title: 'Write your keys to a file',
    text: 'Secrets live in the system keyring. Not in config, not in logs, not in rclone arguments.',
  },
  {
    title: 'Call “unknown” “unencrypted”',
    text: 'An unchecked object says so. SSE-C is confirmed only after a read with the right key.',
  },
  {
    title: 'Pretend every S3 is AWS',
    text: 'Each provider has its own capability profile and quirks, tested against the real service.',
  },
];
