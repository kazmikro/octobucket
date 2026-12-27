export type ProviderStatus = 'available' | 'soon' | 'later';

export interface Provider {
  name: string;
  status: ProviderStatus;
}

export const providers: Provider[] = [
  { name: 'AWS S3', status: 'available' },
  { name: 'Hetzner Object Storage', status: 'available' },
  { name: 'Cloudflare R2', status: 'available' },
  { name: 'MinIO', status: 'available' },
  { name: 'RustFS', status: 'available' },
  { name: 'Backblaze B2', status: 'available' },
  { name: 'FTP & FTPS', status: 'available' },
  { name: 'SFTP', status: 'available' },
  { name: 'WebDAV', status: 'soon' },
  { name: 'Dropbox', status: 'later' },
];
