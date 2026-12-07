export const PROTOCOL_VERSION = 1;
export const NATIVE_HOST_NAME = 'com.nexora.downloadmanager';

export type MessageType =
  | 'ping'
  | 'status'
  | 'add_download'
  | 'add_batch_downloads'
  | 'add_torrent'
  | 'get_progress'
  | 'refresh_job'
  | 'open_ui'
  | 'media_detected'
  | 'get_capture_rules';

export interface IpcMessage<T = unknown> {
  version: number;
  request_id?: string;
  type: MessageType;
  payload?: T;
}

export interface IpcResponse<T = unknown> {
  version: number;
  request_id?: string;
  ok: boolean;
  error?: string;
  payload?: T;
}

export interface StatusPayload {
  status: string;
  version: string;
  active_jobs: number;
  completed_jobs?: number;
  total_jobs: number;
  needs_refresh_count: number;
  routing_label?: string;
}

export interface CaptureRulesPayload {
  capture_file_types: string[];
  excluded_sites: string[];
  show_transfer_popup: boolean;
  confirm_browser_downloads: boolean;
}

export interface AddDownloadPayload {
  url: string;
  filename?: string;
  source_page_url?: string;
  content_length?: number;
  mime_type?: string;
  headers?: Record<string, string>;
}

export interface AddBatchDownloadsPayload {
  items: AddDownloadPayload[];
}

export interface AddTorrentPayload {
  magnet_or_path: string;
  torrent_base64?: string;
}

export interface ProgressSummaryItem {
  id: string;
  filename: string;
  status: string;
  total_size: number;
  downloaded_bytes: number;
  speed_bps: number;
}

export interface MediaDetectedPayload {
  url: string;
  filename?: string;
  mime_type?: string;
  content_length?: number;
  source_page_url?: string;
  tab_title?: string;
  headers?: Record<string, string>;
}

export interface DetectedMediaItem extends MediaDetectedPayload {
  id: string;
  tab_id: number;
  detected_at: number;
}
