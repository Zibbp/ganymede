import { ArchiveStatus, isArchiveActive } from "@/app/util/archiveStatus";
import {
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import useAxios, { ApiResponse } from "./useAxios";
import { Channel } from "./useChannels";
import { Playlist } from "./usePlaylist";
import { AxiosInstance } from "axios";
import { NullResponse } from "./usePlayback";
import type { Queue } from "./useQueue";

export interface PaginationResponse<T> {
  offset: number;
  limit: number;
  total_count: number;
  pages: number;
  data: T;
}

export interface Video {
  id: string;
  ext_id: string;
  ext_stream_id?: string;
  clip_ext_vod_id?: string;
  platform: Platform;
  type: VideoType;
  title: string;
  duration: number;
  clip_vod_offset?: number;
  views: number;
  resolution: string;
  sprite_thumbnails_columns: number;
  sprite_thumbnails_enabled: boolean;
  sprite_thumbnails_height: number;
  sprite_thumbnails_images: string[];
  sprite_thumbnails_interval: number;
  sprite_thumbnails_rows: number;
  sprite_thumbnails_width: number;
  thumbnail_path: string;
  web_thumbnail_path: string;
  video_path: string;
  chat_path?: string;
  live_chat_path?: string;
  live_chat_convert_path?: string;
  chat_video_path?: string;
  info_path: string;
  folder_name: string;
  file_name: string;
  tmp_video_download_path: string;
  tmp_video_convert_path: string;
  tmp_video_hls_path: string;
  tmp_chat_download_path: string;
  tmp_live_chat_download_path: string;
  tmp_live_chat_convert_path: string;
  tmp_chat_render_path: string;
  status: ArchiveStatus;
  streamed_at: Date;
  video_start_at?: string | null;
  updated_at: Date;
  created_at: Date;
  edges: VideoEdges;
  local_views?: number;
  locked: boolean;
  notes: string;
  caption_path: string;
  storage_size_bytes?: number;
}

export interface VideoDetails extends Video {
  live_preview_available: boolean;
}

export interface VideoEdges {
  queue?: Queue;
  channel: Channel;
  muted_segments?: MutedSegment[];
  chapters?: Chapter[];
}

export enum Platform {
  Twitch = "twitch",
  Youtube = "youtube",
  Kick = "kick",
}

export enum VideoType {
  Archive = "archive",
  Clip = "clip",
  Live = "live",
  Highlight = "highlight",
  Upload = "upload",
}

export enum VideoSortBy {
  Date = "date", // streamed at / published at / uploaded at
  Views = "views", // source views
  LocalViews = "local_views", // local views
  Created = "created", // when added to Ganymede
}

export enum VideoOrder {
  Asc = "asc",
  Desc = "desc",
}

export enum AdminVideoSortBy {
  Date = "date",
  Created = "created",
  Title = "title",
  Type = "type",
  Locked = "locked",
  StorageSize = "storage_size_bytes",
  Channel = "channel",
}

export enum SearchField {
  Title = "title",
  Notes = "notes",
  Id = "id",
  ExtId = "ext_id",
  Chapter = "chapter",
  ChannelName = "channel_name",
  ChannelId = "channel_id",
  ChannelExtId = "channel_ext_id",
}

export interface MutedSegment {
  id: string;
  start: number;
  end: number;
}

export interface Chapter {
  id: string;
  start: number;
  end: number;
  type?: string;
  title?: string;
}

export interface CreateVodRequest {
  id: string;
  channel_id: string;
  ext_id: string;
  platform: Platform;
  type: VideoType;
  title: string;
  duration: number;
  views: number;
  resolution?: string;
  status: ArchiveStatus;
  thumbnail_path?: string;
  web_thumbnail_path: string;
  video_path: string;
  chat_path?: string;
  chat_video_path?: string;
  info_path?: string;
  caption_path?: string;
  streamed_at: string;
  locked: boolean;
  notes?: string;
}

export interface ChatHistogramData {
  [timestamp: string]: number;
}

type FetchVideoOptions = {
  id: string;
  with_channel: boolean;
  with_muted_segments: boolean;
  with_chapters: boolean;
};

const fetchVideo = async (
  id: string,
  withChannel: boolean,
  withChapters: boolean,
  withMutedSegments: boolean
): Promise<VideoDetails> => {
  const response = await useAxios.get<ApiResponse<VideoDetails>>(`/api/v1/vod/${id}`, {
    params: {
      with_channel: withChannel,
      with_chapters: withChapters,
      with_muted_segments: withMutedSegments,
    },
  });
  return response.data.data;
};

type FetchVideosFilterOptions = {
  limit: number;
  offset: number;
  types?: Array<VideoType>;
  channel_id?: string;
  playlist_id?: string;
  statuses?: ArchiveStatus[];
  sort_by?: VideoSortBy | AdminVideoSortBy;
  order?: VideoOrder;
  q?: string;
};

const fetchVideosFilter = async (
  limit: number,
  offset: number,
  types?: Array<VideoType>,
  channel_id?: string,
  playlist_id?: string,
  statuses?: ArchiveStatus[],
  sort_by?: VideoSortBy | AdminVideoSortBy,
  order?: VideoOrder,
  q?: string
): Promise<PaginationResponse<Array<Video>>> => {
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  const queryParams: { [key: string]: any } = {};

  // Add query parameters conditionally based on whether they are provided
  if (channel_id) {
    queryParams.channel_id = channel_id;
  }
  if (playlist_id) {
    queryParams.playlist_id = playlist_id;
  }
  if (types && types.length > 0) {
    queryParams.types = types.join(",");
  }
  if (statuses?.length) {
    queryParams.status = statuses.join(",");
  }
  if (sort_by) {
    queryParams.sort_by = sort_by;
  }
  if (order) {
    queryParams.order = order;
  }
  if (q) {
    queryParams.q = q;
  }

  const response = await useAxios.get<
    ApiResponse<PaginationResponse<Array<Video>>>
  >("/api/v1/vod/paginate", {
    params: {
      limit,
      offset,
      ...queryParams, // Spread the conditional query parameters
    },
  });

  return response.data.data;
};

const useFetchVideosFilter = (params: FetchVideosFilterOptions) => {
  const {
    limit,
    offset,
    types,
    channel_id,
    playlist_id,
    statuses,
    sort_by,
    order,
    q,
  } = params;

  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  let queryKey: any[];
  if (channel_id) {
    queryKey = [
      "channel_videos",
      channel_id,
      limit,
      offset,
      types,
      statuses,
      sort_by,
      order,
      q,
    ];
  } else if (playlist_id) {
    queryKey = [
      "playlist_videos",
      playlist_id,
      limit,
      offset,
      types,
      statuses,
      sort_by,
      order,
      q,
    ];
  } else {
    queryKey = ["videos", limit, offset, types, statuses, sort_by, order, q]; // Fetch videos without channel_id or playlist_id
  }

  return useQuery<PaginationResponse<Array<Video>>, Error>({
    queryKey,
    queryFn: () =>
      fetchVideosFilter(
        limit,
        offset,
        types,
        channel_id,
        playlist_id,
        statuses,
        sort_by,
        order,
        q
      ),
    placeholderData: keepPreviousData, // previous data is kept until the new data is swapped in. This prevents flashing when changing pages, filtering, etc.
    refetchInterval: (query) => query.state.data?.data.some(video => isArchiveActive(video.status)) ? 5000 : false,
  });
};

const useFetchVideo = (params: FetchVideoOptions) => {
  const { id, with_channel, with_chapters, with_muted_segments } = params;
  return useQuery({
    queryKey: ["video", id, with_channel, with_chapters, with_muted_segments],
    queryFn: () =>
      fetchVideo(id, with_channel, with_chapters, with_muted_segments),
    refetchInterval: (query) => {
      const video = query.state.data;
      return video && isArchiveActive(video.status)
        ? 5000
        : false;
    },
    refetchOnMount: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    refetchIntervalInBackground: false,
  });
};

const searchVideos = async (
  limit: number,
  offset: number,
  query: string,
  types?: Array<VideoType>,
  fields?: Array<SearchField>,
  sort_by?: VideoSortBy,
  order?: VideoOrder
): Promise<PaginationResponse<Array<Video>>> => {
  const queryParams: { [key: string]: unknown } = {};
  if (types && types.length > 0) {
    queryParams.types = types.join(",");
  }
  if (fields && fields.length > 0) {
    queryParams.fields = fields.join(",");
  }
  if (sort_by) {
    queryParams.sort_by = sort_by;
  }
  if (order) {
    queryParams.order = order;
  }
  const response = await useAxios.get<
    ApiResponse<PaginationResponse<Array<Video>>>
  >("/api/v1/vod/search", {
    params: {
      limit,
      offset,
      q: query,
      ...queryParams,
    },
  });

  return response.data.data;
};

interface SearchVideosOptions {
  types: Array<VideoType>;
  fields?: Array<SearchField>;
  limit: number;
  offset: number;
  query: string;
  sort_by: VideoSortBy;
  order: VideoOrder;
}

const useSearchVideos = (
  params: SearchVideosOptions,
  enabled: boolean = true
) => {
  const { limit, offset, types, query, fields, sort_by, order } = params;
  return useQuery<PaginationResponse<Array<Video>>, Error>({
    queryKey: ["search", limit, offset, types, query, fields, sort_by, order],
    queryFn: () =>
      searchVideos(limit, offset, query, types, fields, sort_by, order),
    placeholderData: keepPreviousData, // previous data is kept until the new data is swapped in. This prevents flashing when changing pages, filtering, etc.
    refetchInterval: (query) => query.state.data?.data.some(video => isArchiveActive(video.status)) ? 5000 : false,
    enabled: enabled,
  });
};

const getPlaylistsForVideo = async (
  video_id: string
): Promise<Array<Playlist>> => {
  const response = await useAxios.get<ApiResponse<Array<Playlist>>>(
    `/api/v1/vod/${video_id}/playlist`
  );
  return response.data.data;
};

const useGetPlaylistsForVideo = (video_id: string) => {
  return useQuery({
    queryKey: ["video", "playlists", video_id],
    queryFn: () => getPlaylistsForVideo(video_id),
    placeholderData: keepPreviousData,
  });
};

const deleteVideo = async (
  axiosPrivate: AxiosInstance,
  id: string,
  deleteFiles: boolean
): Promise<NullResponse> => {
  const response = await axiosPrivate.delete(`/api/v1/vod/${id}`, {
    params: {
      delete_files: deleteFiles,
    },
  });
  return response.data.data;
};

interface DeleteVideoVariables {
  axiosPrivate: AxiosInstance;
  id: string;
  deleteFiles: boolean;
}

const useDeleteVideo = () => {
  const queryClient = useQueryClient();
  return useMutation<NullResponse, Error, DeleteVideoVariables>({
    mutationFn: ({ axiosPrivate, id, deleteFiles }) =>
      deleteVideo(axiosPrivate, id, deleteFiles),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["videos"] });
    },
  });
};

const createVideo = async (
  axiosPrivate: AxiosInstance,
  videoData: CreateVodRequest
): Promise<ApiResponse<Video>> => {
  const response = await axiosPrivate.post("/api/v1/vod", videoData);
  return response.data.data;
};

const editVideo = async (
  axiosPrivate: AxiosInstance,
  videoData: CreateVodRequest,
  videoId: string
): Promise<ApiResponse<Video>> => {
  const response = await axiosPrivate.put(`/api/v1/vod/${videoId}`, videoData);
  return response.data.data;
};

const useCreateVideo = () => {
  const queryClient = useQueryClient();
  return useMutation<
    ApiResponse<Video>,
    Error,
    {
      axiosPrivate: AxiosInstance;
      videoData: CreateVodRequest;
    }
  >({
    mutationFn: ({ axiosPrivate, videoData }) =>
      createVideo(axiosPrivate, videoData),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["videos"] });
    },
  });
};

const useEditVideo = () => {
  const queryClient = useQueryClient();
  return useMutation<
    ApiResponse<Video>,
    Error,
    {
      axiosPrivate: AxiosInstance;
      videoData: CreateVodRequest;
      videoId: string;
    }
  >({
    mutationFn: ({ axiosPrivate, videoData, videoId }) =>
      editVideo(axiosPrivate, videoData, videoId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["videos"] });
    },
  });
};

const lockVideo = async (
  axiosPrivate: AxiosInstance,
  videoId: string,
  locked: boolean
) => {
  const response = await axiosPrivate.post(
    `/api/v1/vod/${videoId}/lock`,
    {},
    {
      params: {
        locked: locked,
      },
    }
  );
  return response.data;
};

const useLockVideo = () => {
  const queryClient = useQueryClient();
  return useMutation<
    ApiResponse<NullResponse>,
    Error,
    {
      axiosPrivate: AxiosInstance;
      videoId: string;
      locked: boolean;
      invalidateVideoQueries?: boolean;
    }
  >({
    mutationFn: ({ axiosPrivate, videoId, locked }) =>
      lockVideo(axiosPrivate, videoId, locked),
    onSuccess: async (_, variables) => {
      if (variables.invalidateVideoQueries === false) {
        return;
      }

      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ["videos"] }),
        queryClient.invalidateQueries({ queryKey: ["channel_videos"] }),
        queryClient.invalidateQueries({ queryKey: ["playlist_videos"] }),
        queryClient.invalidateQueries({ queryKey: ["search"] }),
      ]);
    },
  });
};

const updateVideoNotes = async (
  axiosPrivate: AxiosInstance,
  videoId: string,
  notes: string
): Promise<ApiResponse<Video>> => {
  const response = await axiosPrivate.put(`/api/v1/vod/${videoId}/notes`, {
    notes,
  });
  return response.data;
};

const useUpdateVideoNotes = () => {
  const queryClient = useQueryClient();
  return useMutation<
    ApiResponse<Video>,
    Error,
    {
      axiosPrivate: AxiosInstance;
      videoId: string;
      notes: string;
    }
  >({
    mutationFn: ({ axiosPrivate, videoId, notes }) =>
      updateVideoNotes(axiosPrivate, videoId, notes),
    onSuccess: (data, variables) => {
      queryClient.invalidateQueries({ queryKey: ["video", variables.videoId] });
      queryClient.invalidateQueries({ queryKey: ["search"] });
    },
  });
};

const generateStaticThumbnail = async (
  axiosPrivate: AxiosInstance,
  videoId: string
) => {
  const response = await axiosPrivate.post(
    `/api/v1/vod/${videoId}/generate-static-thumbnail`
  );
  return response.data;
};

const useGenerateStaticThumbnail = () => {
  return useMutation<
    ApiResponse<NullResponse>,
    Error,
    {
      axiosPrivate: AxiosInstance;
      videoId: string;
    }
  >({
    mutationFn: ({ axiosPrivate, videoId }) =>
      generateStaticThumbnail(axiosPrivate, videoId),
  });
};

const generateSpriteThumbnails = async (
  axiosPrivate: AxiosInstance,
  videoId: string
) => {
  const response = await axiosPrivate.post(
    `/api/v1/vod/${videoId}/generate-sprite-thumbnails`
  );
  return response.data;
};

const useGenerateSpriteThumbnails = () => {
  return useMutation<
    ApiResponse<NullResponse>,
    Error,
    {
      axiosPrivate: AxiosInstance;
      videoId: string;
    }
  >({
    mutationFn: ({ axiosPrivate, videoId }) =>
      generateSpriteThumbnails(axiosPrivate, videoId),
  });
};

const getVideoByExternalId = async (extId: string): Promise<Video> => {
  const response = await useAxios.get<ApiResponse<Video>>(
    `/api/v1/vod/external_id/${extId}`
  );
  return response.data.data;
};

const useGetVideoByExternalId = (extId?: string) => {
  return useQuery({
    queryKey: ["video", extId],
    queryFn: () => getVideoByExternalId(extId!),
    enabled: !!extId,
    refetchInterval: false,
    refetchOnMount: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    refetchIntervalInBackground: false,
    retry: false,
  });
};

const getVideoClips = async (id: string): Promise<Video[]> => {
  const response = await useAxios.get<ApiResponse<Array<Video>>>(
    `/api/v1/vod/${id}/clips`
  );
  return response.data.data;
};

const useGetVideoClips = (id: string) => {
  return useQuery({
    queryKey: ["video_clips", id],
    queryFn: () => getVideoClips(id),
    refetchInterval: false,
    refetchOnMount: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    refetchIntervalInBackground: false,
  });
};

const getVideoChatHistogram = async (
  id: string
): Promise<ChatHistogramData> => {
  const response = await useAxios.get<ApiResponse<ChatHistogramData>>(
    `/api/v1/vod/${id}/chat/histogram`
  );
  return response.data.data;
};

const useGetVideoChatHistogram = (id: string) => {
  return useQuery({
    queryKey: ["video_chat_histogram", id],
    queryFn: () => getVideoChatHistogram(id),
    refetchInterval: false,
    refetchOnMount: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    refetchIntervalInBackground: false,
  });
};

const getVideoFFprobe = async (id: string): Promise<unknown> => {
  const response = await useAxios.post<ApiResponse<unknown>>(
    `/api/v1/vod/${id}/ffprobe`
  );
  return response.data.data;
};

const useGetVideoFFprobe = (id: string, enabled: boolean = true) => {
  return useQuery({
    queryKey: ["video_ffprobe", id],
    queryFn: () => getVideoFFprobe(id),
    enabled,
    refetchInterval: false,
    refetchOnMount: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    refetchIntervalInBackground: false,
  });
};

export {
  fetchVideosFilter,
  useFetchVideosFilter,
  fetchVideo,
  useFetchVideo,
  useGetPlaylistsForVideo,
  useDeleteVideo,
  useCreateVideo,
  useEditVideo,
  useLockVideo,
  useUpdateVideoNotes,
  useGenerateStaticThumbnail,
  useSearchVideos,
  useGetVideoByExternalId,
  useGetVideoClips,
  useGenerateSpriteThumbnails,
  useGetVideoChatHistogram,
  useGetVideoFFprobe,
};
