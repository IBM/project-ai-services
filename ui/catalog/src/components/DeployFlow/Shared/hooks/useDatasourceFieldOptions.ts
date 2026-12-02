import { useReducer, useEffect } from "react";
import { fetchDatasourceData } from "@/api/connectors.api";

interface State {
  options: string[];
  loading: boolean;
  error: string | null;
}

type Action =
  | { type: "RESET" }
  | { type: "FETCH_START" }
  | { type: "FETCH_SUCCESS"; payload: string[] }
  | { type: "FETCH_ERROR"; payload: string };

const initialState: State = { options: [], loading: false, error: null };

// Reduces the option-loading lifecycle of one datasource-backed field
function reducer(state: State, action: Action): State {
  switch (action.type) {
    case "RESET":
      return initialState;
    case "FETCH_START":
      return { options: [], loading: true, error: null };
    case "FETCH_SUCCESS":
      return { options: action.payload, loading: false, error: null };
    case "FETCH_ERROR":
      return { options: [], loading: false, error: action.payload };
    default:
      return state;
  }
}

/**
 * Loads the options of a datasource-backed field. Does nothing while `url` is null and
 * cancels the in-flight request whenever the url changes or the field unmounts.
 */
export function useDatasourceFieldOptions(url: string | null): State {
  const [state, dispatch] = useReducer(reducer, initialState);

  useEffect(() => {
    if (!url) {
      dispatch({ type: "RESET" });
      return;
    }

    const controller = new AbortController();
    dispatch({ type: "FETCH_START" });

    fetchDatasourceData(url, { signal: controller.signal })
      .then((response) => {
        if (controller.signal.aborted) return;
        dispatch({
          type: "FETCH_SUCCESS",
          payload: response.data ?? [],
        });
      })
      .catch((err: unknown) => {
        if (controller.signal.aborted) return;
        dispatch({
          type: "FETCH_ERROR",
          payload:
            err instanceof Error ? err.message : "Failed to load options",
        });
      });

    return () => {
      controller.abort();
    };
  }, [url]);

  return url ? state : initialState;
}
