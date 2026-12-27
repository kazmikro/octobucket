export type ArmTone = 'purple' | 'amber';

export interface Arm {
  title: string;
  text: string;
  tone: ArmTone;
  icon: string;
}

export const arms: Arm[] = [
  {
    title: 'Browse',
    text: 'Buckets, prefixes and long listings with paging, search and full metadata.',
    tone: 'purple',
    icon: 'M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z',
  },
  {
    title: 'Encrypt',
    text: 'A vault of named SSE-C keys, defaults per connection and per bucket.',
    tone: 'purple',
    icon: 'M6 11h12a2 2 0 0 1 2 2v6a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2v-6a2 2 0 0 1 2-2zM8 11V7a4 4 0 0 1 8 0v4',
  },
  {
    title: 'Check',
    text: 'See how each object is encrypted – checked lazily, cached, never guessed.',
    tone: 'purple',
    icon: 'M18 11a7 7 0 1 1-14 0 7 7 0 0 1 14 0zM20 20l-4-4M8.5 11l2 2 3.5-4',
  },
  {
    title: 'Recover',
    text: 'Versions, delete markers and a Deleted Objects view. Restore in one click.',
    tone: 'purple',
    icon: 'M3 12a9 9 0 1 0 3-6.7L3 8M3 3v5h5M12 7v5l3 2',
  },
  {
    title: 'Sync',
    text: 'Local, S3, FTP and SFTP in any direction, powered by rclone, with filters.',
    tone: 'amber',
    icon: 'M17 3l4 4-4 4M21 7H8M7 21l-4-4 4-4M3 17h13',
  },
  {
    title: 'Preview',
    text: 'Every sync starts with a dry run and may only do what it showed.',
    tone: 'amber',
    icon: 'M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12zM15 12a3 3 0 1 1-6 0 3 3 0 0 1 6 0z',
  },
  {
    title: 'Keep secrets',
    text: 'Credentials live in KWallet or GNOME Keyring, never in files or logs.',
    tone: 'amber',
    icon: 'M12 15a4 4 0 1 1-8 0 4 4 0 0 1 8 0zM11 12l9-9M17 6l3 3M14 9l2 2',
  },
  {
    title: 'Administer',
    text: 'Policies, lifecycle rules, Object Lock and versioning – without raw JSON.',
    tone: 'amber',
    icon: 'M12 3v3M12 18v3M4.2 4.2l2.1 2.1M17.7 17.7l2.1 2.1M3 12h3M18 12h3M16 12a4 4 0 1 1-8 0 4 4 0 0 1 8 0z',
  },
];
