import axios from "axios";
import { env } from "@/app/lib/runtimeEnv";
import { useRouter } from "next/navigation";
import useAuthStore from "../store/useAuthStore";
import { getQueryClient } from "@/app/get-query-client";
import { showNotification } from "@mantine/notifications";

export interface ApiResponse<T> {
  success: boolean;
  data: T;
  message: string;
}

const useAxios = axios.create({
  baseURL: env("NEXT_PUBLIC_API_URL"),
  headers: {
    "Content-Type": "application/json",
  },
  // Public read hooks can hit routes gated by REQUIRE_LOGIN/FORCE_LOGIN, so
  // always include the session cookie when the API is on another origin.
  withCredentials: true,
});

export const useAxiosPrivate = () => {
  const router = useRouter();
  const { logout } = useAuthStore();

  const axiosPrivate = axios.create({
    baseURL: env("NEXT_PUBLIC_API_URL"),
    headers: {
      "Content-Type": "application/json",
    },
    withCredentials: true, // Send cookies with requests
  });

  axiosPrivate.interceptors.response.use(
    function (response) {
      return response;
    },
    async (err) => {
      const prevRequest = err?.config;
      const status = err?.response?.status;
      if (status === 401 && !prevRequest?.sent) {
        console.debug("401 detected in private request");
        // clear auth state and any cached privileged server data
        logout();
        getQueryClient().clear();

        router.push("/login");
        if (prevRequest) prevRequest.sent = true;
      }
      showNotification({
        color: "red",
        title: "Request error",
        message:
          err?.response?.data?.message ||
          err?.message ||
          "Request failed",
      });
      return Promise.reject(err);
    }
  );

  return axiosPrivate;
};

export default useAxios;
