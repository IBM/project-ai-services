"""
Db2 client and query builder for IBM Db2 (Db2 for i / Db2 LUW).

Provides connection management, schema inspection, identifier quoting,
and server-side streaming cursor execution.
"""
from __future__ import annotations

import logging
import ssl
import time
from dataclasses import dataclass, field
from typing import Any, Iterator, List, Optional, Sequence, Tuple

from forecast.data_loader.exceptions import (
    DBAuthError,
    DBColumnNotFoundError,
    DBConnectionError,
    DBTableNotFoundError,
    DBTLSConfigError,
    InvalidTableReferenceError,
)
from forecast.settings import settings

logger = logging.getLogger(__name__)

# Mapepire job options. Db2 for i returns DATE values in the job's date format (for example
# MM/DD/YY with a two-digit year); ISO gives YYYY-MM-DD, which can be parsed without guessing.
# TIME is left at its default hh:mm:ss, since ISO time would use dots as separators.
_JOB_OPTIONS = {"date format": "iso"}


def _is_certificate_failure(exc: BaseException) -> bool:
    """Tell whether a connect error is the server certificate failing verification.

    Mapepire may re-raise the SSL error as a plain exception, so the text is checked as well
    as the type, along the whole chain of causes.
    """
    seen = set()
    while exc is not None and id(exc) not in seen:
        seen.add(id(exc))
        if isinstance(exc, ssl.SSLCertVerificationError) or "certificate_verify_failed" in str(exc).lower():
            return True
        exc = exc.__cause__ or exc.__context__
    return False


@dataclass
class ColumnInfo:
    """Metadata for a single database column.

    ``name`` is the catalogue spelling. ``table_schema`` / ``table_name`` are the catalogue
    spelling of the owning table (``table_schema`` is None when the table was requested
    without a schema); they are not part of equality.
    """

    name: str
    type: str
    nullable: bool = True
    table_schema: Optional[str] = field(default=None, compare=False)
    table_name: Optional[str] = field(default=None, compare=False)

    @property
    def table_ref(self) -> Optional[str]:
        """Catalogue-spelled 'SCHEMA.TABLE' or 'TABLE' reference, or None if unknown."""
        if self.table_name is None:
            return None
        if self.table_schema is None:
            return self.table_name
        return f"{self.table_schema}.{self.table_name}"


class Db2Client:
    """Client for interacting with IBM Db2 databases.

    Supports connection testing, metadata inspection, and streaming batch extraction.
    """

    def __init__(
        self,
        host: str,
        database: str,
        username: str,
        password: str,
        port: int = settings.forecast.mapepire_port,
        connect_timeout: int = settings.forecast.connector_connect_timeout_s,
        query_timeout: int = settings.forecast.connector_query_timeout_s,
        certificate: Optional[str] = None,
        allow_insecure_connection: bool = False,
        custom_connection: Optional[Any] = None,
    ) -> None:
        """Create a client. The connection is always TLS; the arguments decide how it is checked.

        - ``certificate`` set and ``allow_insecure_connection`` false: the server certificate and
          host name are verified against the system trust store plus that certificate (PEM content
          from the connector's connection details).
        - ``certificate`` empty and ``allow_insecure_connection`` true: no certificate is used at
          all. Nothing is loaded, not even the system trust store, and Mapepire's
          ``ignoreUnauthorized`` is set.
        - Both, or neither, is a configuration error (DBTLSConfigError, raised on connect). The API
          already stores such a connector as FAILED, so this is only a backstop.

        The server's own certificate is never fetched or trusted by the client.
        """
        self.host = host
        self.database = database
        self.username = username
        self.password = password
        self.port = port
        self.connect_timeout = connect_timeout
        self.query_timeout = query_timeout
        self.certificate = certificate or None
        self.allow_insecure_connection = bool(allow_insecure_connection)
        self._conn = custom_connection
        self._server: Optional[Any] = None

    def _build_ssl_context(self) -> ssl.SSLContext:
        """Return the TLS context: the system trust store plus the certificate, or no certificates.

        With allow_insecure_connection the context has nothing loaded and does no verification.
        With a certificate, DBTLSConfigError is raised when it is not valid PEM. The message
        never shows its content. Both set, or neither, is a DBTLSConfigError too.
        """
        # The API stores such a connector as FAILED, so only an old or hand-written one gets here.
        if self.allow_insecure_connection == (self.certificate is not None):
            raise DBTLSConfigError(
                "The connector must have either a certificate or allow_insecure_connection, not both and not neither"
            )
        if self.allow_insecure_connection:
            logger.warning(
                "INSECURE Db2 connection to %s:%s: no certificate is used and the server certificate "
                "is not verified because the connector sets allow_insecure_connection. The traffic is "
                "encrypted but the server is not authenticated, so it can be impersonated. Add a "
                "certificate to the connector to verify it",
                self.host,
                self.port,
            )
            context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)  # loads no certificates at all
            context.check_hostname = False
            context.verify_mode = ssl.CERT_NONE
            return context
        context = ssl.create_default_context(ssl.Purpose.SERVER_AUTH)  # system trust store
        try:
            # A blank value loads nothing and would pass silently, so it is refused here.
            if not self.certificate.strip():
                raise ValueError
            context.load_verify_locations(cadata=self.certificate)
        except (ssl.SSLError, ValueError):
            raise DBTLSConfigError(
                "The connector's certificate does not contain a valid PEM certificate"
            ) from None
        return context

    def _limit_reads(self, seconds: float) -> None:
        """Set how long a single read from the Mapepire websocket may wait for a reply."""
        if self._server is not None:
            self._server.recv_timeout_s = seconds

    def _get_connection(self) -> Any:
        """Return or establish the database connection via Mapepire."""
        if self._conn is not None:
            return self._conn

        try:
            import mapepire_python  # noqa: PLC0415
            import mapepire_python.client.websocket_client as mapepire_ws  # noqa: PLC0415
            from websockets.sync.client import connect as ws_sync_connect  # noqa: PLC0415

            # The default websockets limit of 1 MiB causes error 1009 (message too big)
            # when multi-thousand row batches are returned in a single JSON frame.
            # Mapepire also opens the socket with a fixed 10 s timeout and reads every
            # reply without one, so a hung server would block forever.
            # Patch WebsocketConnection.connect to allow up to 64 MiB frames and to take
            # both timeouts from the DaemonServer: ``connect_timeout_s`` for opening the
            # socket and ``recv_timeout_s`` for each read (None means no limit).
            # It also takes the TLS context from the DaemonServer (``ssl_context``, built by
            # ``_build_ssl_context``) instead of Mapepire's own.
            if not getattr(mapepire_ws.WebsocketConnection, "_max_size_configured", False):
                def _configured_ws_connect(ws_self):
                    server = ws_self.db2_server
                    ws = ws_sync_connect(
                        ws_self.uri,
                        additional_headers=ws_self.headers,
                        open_timeout=getattr(server, "connect_timeout_s", 10),
                        ssl=server.ssl_context,
                        max_size=64 * 1024 * 1024,
                    )
                    recv = ws.recv

                    def recv_with_timeout(timeout=None, decode=None):
                        if timeout is None:
                            timeout = getattr(server, "recv_timeout_s", None)
                        return recv(timeout=timeout, decode=decode)

                    ws.recv = recv_with_timeout
                    return ws

                mapepire_ws.WebsocketConnection.connect = _configured_ws_connect
                mapepire_ws.WebsocketConnection._max_size_configured = True
        except ImportError as exc:
            raise DBConnectionError(
                "mapepire-python is not installed. Required for IBM i Db2 connectivity: "
                "pip install mapepire-python"
            ) from exc

        ssl_context = self._build_ssl_context()

        logger.debug(
            "Connecting to IBM i Db2 via Mapepire: host=%s port=%s user=%s",
            self.host,
            self.port,
            self.username,
        )

        server = mapepire_python.DaemonServer(
            host=self.host,
            user=self.username,
            password=self.password,
            port=self.port,
            # Mapepire's own switch. The TLS context above is what the patched connect uses; this
            # keeps the object saying the same thing.
            ignoreUnauthorized=self.allow_insecure_connection,
        )
        server.ssl_context = ssl_context
        # The connect request is answered within the connect timeout; once connected,
        # reads are limited by the query timeout.
        server.connect_timeout_s = self.connect_timeout
        server.recv_timeout_s = self.connect_timeout

        try:
            self._conn = mapepire_python.connect(connection_details=server, opts=_JOB_OPTIONS)
            self._server = server
            self._limit_reads(self.query_timeout)
            return self._conn
        except Exception as exc:
            err_str = str(exc).lower()
            logger.error("Db2 connection failure on %s:%s - %s", self.host, self.port, exc)
            if _is_certificate_failure(exc):
                # The server answered, but its certificate is not the one the connector trusts
                # (wrong certificate, host name not in it, expired). Retrying cannot change that.
                raise DBTLSConfigError(
                    f"The certificate of Db2 host '{self.host}' was not accepted - {exc}. "
                    "Check the connector's certificate and host, or use allow_insecure_connection."
                ) from exc
            if any(kw in err_str for kw in ("password", "auth", "credentials", "not authorized", "user id", "unauthorized")):
                raise DBAuthError("Authentication to the Db2 source failed. Check the credentials of the connector.") from exc
            raise DBConnectionError(
                "Cannot connect to the Db2 source. Check the host and port of the connector."
            ) from exc

    def test_connection(self) -> bool:
        """Verify database connectivity and credentials with a lightweight ping query."""
        conn = self._get_connection()
        cursor = conn.cursor()
        try:
            cursor.execute("SELECT 1 FROM SYSIBM.SYSDUMMY1")
            cursor.fetchall()
            return True
        except Exception as exc:
            err_str = str(exc).lower()
            if any(kw in err_str for kw in ("password", "auth", "credentials", "not authorized")):
                raise DBAuthError("Authentication to the Db2 source failed. Check the credentials of the connector.") from exc
            raise DBConnectionError("The Db2 source did not answer a test query.") from exc
        finally:
            cursor.close()

    @staticmethod
    def split_table_ref(table: str) -> Tuple[Optional[str], str]:
        """Split a 'SCHEMA.TABLE' or 'TABLE' reference into (schema, table).

        ``schema`` is None when the reference has no schema part; Db2 then resolves the
        table against the session's current schema.
        """
        parts = [part.strip() for part in (table or "").strip().split(".")]
        if len(parts) > 2 or not all(parts):
            raise InvalidTableReferenceError(
                f"Table reference '{table}' must be 'TABLE' or 'SCHEMA.TABLE'"
            )
        if len(parts) == 1:
            return None, parts[0]
        return parts[0], parts[1]

    def list_columns(self, table: str) -> List[ColumnInfo]:
        """Retrieve column names, data types, and nullability for a 'SCHEMA.TABLE' or 'TABLE'.

        The table is matched case-insensitively and the columns carry the catalogue
        spelling of the table and column names, which is what must be quoted in queries
        (quoted identifiers are case-sensitive in Db2). If several tables differ only by
        case, the one spelled exactly as requested is used; otherwise the reference is
        ambiguous and rejected. An unqualified table is looked up in the session's
        current schema.
        """
        schema, name = self.split_table_ref(table)
        conn = self._get_connection()
        cursor = conn.cursor()

        try:
            if schema is None:
                cursor.execute(
                    """
                    SELECT TABLE_SCHEMA, TABLE_NAME, COLUMN_NAME, DATA_TYPE, IS_NULLABLE
                    FROM QSYS2.SYSCOLUMNS
                    WHERE TABLE_SCHEMA = CURRENT SCHEMA AND UPPER(TABLE_NAME) = ?
                    ORDER BY TABLE_NAME, ORDINAL_POSITION
                    """,
                    [name.upper()],
                )
            else:
                cursor.execute(
                    """
                    SELECT TABLE_SCHEMA, TABLE_NAME, COLUMN_NAME, DATA_TYPE, IS_NULLABLE
                    FROM QSYS2.SYSCOLUMNS
                    WHERE UPPER(TABLE_SCHEMA) = ? AND UPPER(TABLE_NAME) = ?
                    ORDER BY TABLE_SCHEMA, TABLE_NAME, ORDINAL_POSITION
                    """,
                    [schema.upper(), name.upper()],
                )
            rows = cursor.fetchall()
        except Exception as exc:
            raise DBConnectionError(f"Failed to query the columns of table '{table}'.") from exc
        finally:
            cursor.close()

        if not rows:
            raise DBTableNotFoundError(
                f"Table '{table}' not found or not accessible to the user of the connector."
            )

        # Group by catalogue (schema, table); more than one group means names differing by case.
        tables: dict[Tuple[str, str], list] = {}
        for row in rows:
            tables.setdefault((row[0].strip(), row[1].strip()), []).append(row)
        if len(tables) > 1:
            exact = [key for key in tables if key[1] == name and (schema is None or key[0] == schema)]
            if len(exact) != 1:
                # The names of the other tables are schema metadata: they go to the log, not to the message.
                logger.error(
                    "Table reference '%s' matches several tables that differ only by case: %s",
                    table, sorted(".".join(key) for key in tables),
                )
                raise InvalidTableReferenceError(
                    f"Table reference '{table}' matches {len(tables)} tables that differ only by case. "
                    "Use the exact spelling."
                )
            tables = {exact[0]: tables[exact[0]]}
        (table_schema, table_name), table_rows = next(iter(tables.items()))

        return [
            ColumnInfo(
                name=row[2].strip(),
                type=row[3].strip() if row[3] else "VARCHAR",
                nullable=str(row[4]).strip().upper() in ("Y", "YES", "TRUE", "1"),
                table_schema=None if schema is None else table_schema,
                table_name=table_name,
            )
            for row in table_rows
        ]

    @staticmethod
    def quote_identifier(identifier: str) -> str:
        """Safely quote a SQL identifier against injection and keyword clashes."""
        sanitized = identifier.replace('"', '""')
        return f'"{sanitized}"'

    def build_select_query(
        self,
        table: str,
        columns: Sequence[str],
        batch_size: int = settings.forecast.loader_chunk_rows,
    ) -> str:
        """Build an optimized, safe SELECT SQL statement for streaming reads.

        ``table`` is 'SCHEMA.TABLE' or 'TABLE'; an unqualified table is resolved by Db2
        against the session's current schema. Every identifier is quoted and no caller
        supplied SQL is accepted.
        """
        schema, name = self.split_table_ref(table)
        quoted_cols = ", ".join(self.quote_identifier(c) for c in columns)
        table_ref = self.quote_identifier(name)
        if schema is not None:
            table_ref = f"{self.quote_identifier(schema)}.{table_ref}"

        # Optimization & non-blocking concurrency hints for Db2
        return f"SELECT {quoted_cols} FROM {table_ref} FOR READ ONLY OPTIMIZE FOR {batch_size} ROWS WITH UR"

    def stream_query_batches(
        self,
        query: str,
        batch_size: int = settings.forecast.loader_chunk_rows,
        fetch_size: int = 2500,
    ) -> Iterator[List[Sequence[Any]]]:
        """Execute a query and yield result rows in batches using fetchmany.

        Fetches in chunks of ``fetch_size`` from the WebSocket transport to avoid
        server-side message spikes, and yields accumulated batches up to ``batch_size``.

        The whole stream, from the execute to the last row, must finish within
        ``query_timeout`` seconds, otherwise DBConnectionError is raised (a transient
        failure). After a timeout the connection is in an undefined state and must be closed.
        """
        conn = self._get_connection()
        cursor = conn.cursor()
        ws_chunk = max(1, min(batch_size, fetch_size))
        deadline = time.monotonic() + self.query_timeout

        def limit_reads_to_deadline() -> None:
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise TimeoutError
            self._limit_reads(remaining)

        try:
            limit_reads_to_deadline()
            cursor.execute(query)
            current_batch: List[Sequence[Any]] = []
            while True:
                limit_reads_to_deadline()
                rows = cursor.fetchmany(ws_chunk)
                if not rows:
                    if current_batch:
                        yield current_batch
                    break

                current_batch.extend(rows)
                if len(current_batch) >= batch_size:
                    yield current_batch
                    current_batch = []
        except TimeoutError as exc:
            raise DBConnectionError(
                f"Db2 query did not finish within the {self.query_timeout}s query timeout"
            ) from exc
        except Exception as exc:
            err_str = str(exc).lower()
            if "not found" in err_str or "does not exist" in err_str or "sql0204" in err_str:
                raise DBTableNotFoundError("The table was not found while it was being read.") from exc
            if any(kw in err_str for kw in ("column", "undefined column", "sql0206")):
                raise DBColumnNotFoundError("A column was rejected while the table was being read.") from exc
            if any(kw in err_str for kw in ("auth", "not authorized", "permission", "sql0551")):
                raise DBAuthError("Permission was denied while the table was being read.") from exc
            raise DBConnectionError("Reading the table from the Db2 source failed.") from exc
        finally:
            # Closing the cursor talks to the server, so it gets the connect timeout
            # instead of what is left of the query timeout.
            self._limit_reads(self.connect_timeout)
            try:
                cursor.close()
            except Exception as exc:
                logger.warning("Error closing Db2 cursor: %s", exc)
            self._limit_reads(self.query_timeout)

    def close(self) -> None:
        """Close the active database connection if open."""
        if self._conn is not None:
            try:
                self._conn.close()
                logger.debug("Db2 connection closed.")
            except Exception as exc:
                logger.warning("Error closing Db2 connection: %s", exc)
            finally:
                self._conn = None
                self._server = None

    def __enter__(self) -> Db2Client:
        return self

    def __exit__(self, exc_type, exc_val, exc_tb) -> None:
        self.close()
