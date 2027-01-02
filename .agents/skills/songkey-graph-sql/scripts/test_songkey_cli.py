import io
import json
import sys
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import songkey_cli as cli  # noqa: E402


class SongKeyCLITests(unittest.TestCase):
    def test_helpers_degree_props_csv_and_summary(self):
        self.assertEqual(cli.parse_node_degree({"degree": "3"}, {}), 3)
        self.assertEqual(cli.parse_node_degree({}, {"degree": "bad"}), 1)
        self.assertEqual(cli.parse_node_degree({"degree": -2}, {}), 1)
        self.assertEqual(cli.parse_props_json('{"a": 1, "b": null}'), {"a": "1", "b": ""})
        with self.assertRaises(RuntimeError):
            cli.parse_props_json("[1, 2]")
        self.assertEqual(cli.split_csv_args(["users.id, roles.id", " orders.id , users.id "]), ["users.id", "roles.id", "orders.id"])

        summary = cli.summarize_graph({
            "Nodes": [
                {"id": 2, "label": "users", "name": "email", "unique": True, "degree": 1, "properties": {"comment": "邮箱"}},
                {"id": 1, "label": "users", "name": "id", "unique": True, "degree": 1, "properties": {"type": "bigint"}},
                {"id": 3, "label": "orders", "name": "user_id", "unique": False, "degree": 2, "properties": {}},
            ],
            "Relations": [
                {"id": 20, "type": "FK", "from_node": {"id": 3}, "to_node": {"id": 1}, "to_node_is_unique": True, "properties": {"constraint": "fk_u"}},
                {"id": 10, "type": "SAME_TABLE", "from_node": {"id": 1}, "to_node": {"id": 2}},
                {"id": 15, "type": "INFERRED_FK", "from_node": {"id": 1}, "to_node": {"id": 3}, "to_node_is_unique": False},
            ],
        })
        self.assertEqual(summary["table_count"], 2)
        self.assertEqual([c["id"] for c in summary["tables"]["users"]], [1, 2])
        self.assertEqual(summary["tables"]["users"][1]["comment"], "邮箱")
        self.assertEqual([e["id"] for e in summary["cross_table_relations"]], [15, 20])
        self.assertEqual(summary["cross_table_relations"][1]["from"], "orders.user_id")

    def _run_cli(self, argv, fake_responses, stdin_text=""):
        calls = []

        def fake_req(base_url, method, path, body=None):
            calls.append((base_url, method, path, body))
            return fake_responses.pop(0)

        out = io.StringIO()
        err = io.StringIO()
        with mock.patch.object(cli, "request_json", side_effect=fake_req), \
                mock.patch.object(sys, "stdin", io.StringIO(stdin_text)), \
                redirect_stdout(out), \
                redirect_stderr(err):
            parser = cli.build_parser()
            args = parser.parse_args(argv)
            if getattr(args, "sub_url", None):
                args.url = args.sub_url
            args.func(args)
        return calls, out.getvalue(), err.getvalue()

    def test_health_and_graph_summary(self):
        calls, out, _ = self._run_cli(["--url", "http://x:9", "health"], [{"attach": {"status": "healthy"}}])
        self.assertEqual(calls[0], ("http://x:9", "GET", "/health", None))
        self.assertIn("healthy", out)

        calls, out, _ = self._run_cli(
            ["graph", "--url", "http://x:9", "--label", "users", "--summary"],
            [{"attach": {"result": {"Nodes": [{"id": 1, "label": "users", "name": "id"}], "Relations": []}}}],
        )
        self.assertEqual(calls[0][2], "/graph?label=users")
        self.assertEqual(json.loads(out)["table_count"], 1)

    def test_query_path_and_generate_sql_only(self):
        calls, out, err = self._run_cli(
            ["query-path", "--start", "users.id", "--end", "orders.id", "--dialect", "postgres", "--sql-only"],
            [{"attach": {"result": {"sql": {"sql": "SELECT 1;", "warnings": ["w1"]}}}}],
        )
        self.assertEqual(calls[0][2], "/queryPath")
        self.assertEqual(out.strip(), "SELECT 1;")
        self.assertIn("w1", err)

        calls, out, err = self._run_cli(
            ["generate-sql", "--start", "users.id", "--end", "orders.id", "--join", "INNER", "--sql-only"],
            [{"attach": {"result": {"sql": "SELECT 2;", "warnings": ["w2"]}}}],
        )
        self.assertEqual(calls[0][2], "/generateSql")
        self.assertEqual(calls[0][3]["join_type"], "INNER")
        self.assertEqual(out.strip(), "SELECT 2;")
        self.assertIn("w2", err)

    def test_import_ddl_replace_and_clear_graph(self):
        calls, _, _ = self._run_cli(
            ["import-ddl", "--replace", "--infer"],
            [{"attach": {"result": {"node_count": 2}}}],
            stdin_text="CREATE TABLE t (id INT PRIMARY KEY);",
        )
        self.assertEqual(calls[0][2], "/importDdl")
        self.assertTrue(calls[0][3]["clear_existing"])
        self.assertTrue(calls[0][3]["infer_relations"])

        calls, _, _ = self._run_cli(["clear-graph"], [{"attach": {"result": {"deleted_nodes": 2}}}])
        self.assertEqual(calls[0][1:3], ("POST", "/clearGraph"))

    def test_node_and_relation_mutations(self):
        calls, _, _ = self._run_cli(
            ["add-node", "--field", "users.bio", "--degree", "2", "--type", "text", "--comment", "简介", "--props", '{"src":"manual"}'],
            [{"attach": {"result": []}}],
        )
        node_body = calls[0][3][0]
        self.assertEqual(node_body["degree"], 2)
        self.assertEqual(node_body["properties"]["src"], "manual")
        self.assertEqual(node_body["properties"]["comment"], "简介")

        calls, _, _ = self._run_cli(
            ["update-node", "--field", "users.bio", "--props", '{"k":"v"}', "--replace-props"],
            [
                {"attach": {"result": {"Nodes": [{"id": 7, "label": "users", "name": "bio", "unique": True, "degree": "invalid", "properties": {"old": "1"}}]}}},
                {"attach": {"result": []}},
            ],
        )
        upd_body = calls[1][3][0]
        self.assertEqual(upd_body["degree"], 1)
        self.assertTrue(upd_body["replace_properties"])
        self.assertNotIn("old", upd_body["properties"])
        self.assertEqual(upd_body["properties"]["k"], "v")

        calls, _, _ = self._run_cli(
            ["link", "--from", "orders.user_id", "--to", "users.id", "--type", "FK", "--bidirectional", "--props", '{"note":"b"}'],
            [
                {"attach": {"result": {"Nodes": [{"id": 1}], "Relations": [{"id": 10}]}}},
                {"attach": {"result": {"Nodes": [{"id": 2}], "Relations": [{"id": 11}]}}},
            ],
        )
        self.assertEqual(calls[0][3]["properties"], {"note": "b"})
        self.assertNotIn("to_node_is_unique", calls[0][3])
        self.assertEqual(calls[1][3]["from_node"], {"label": "users", "name": "id"})

        calls_nu, _, _ = self._run_cli(
            ["link", "--from", "orders.user_id", "--to", "users.id", "--not-to-unique"],
            [{"attach": {"result": {"Relations": [{"id": 12}]}}}],
        )
        self.assertIs(calls_nu[0][3]["to_node_is_unique"], False)

        calls_tu, _, _ = self._run_cli(
            ["link", "--from", "orders.user_id", "--to", "users.id", "--to-unique"],
            [{"attach": {"result": {"Relations": [{"id": 13}]}}}],
        )
        self.assertIs(calls_tu[0][3]["to_node_is_unique"], True)

        calls, _, _ = self._run_cli(
            ["update-relation", "--from", "orders.user_id", "--to", "users.id", "--type", "FK", "--props", '{"note":"u"}', "--replace-props"],
            [
                {"attach": {"result": {"Relations": [{"id": 10, "to_node_is_unique": True}]}}},
                {"attach": {"result": {"Relations": [{"id": 10}]}}},
            ],
        )
        self.assertEqual(calls[1][2], "/setRelation")
        self.assertTrue(calls[1][3]["to_node_is_unique"])
        self.assertTrue(calls[1][3]["replace_properties"])

        calls, _, _ = self._run_cli(
            ["unlink", "--from", "orders.user_id", "--to", "users.id", "--type", "FK", "--bidirectional"],
            [{"attach": {"result": {"Relations": [{"id": 10}, {"id": 11}]}}}],
        )
        self.assertEqual(len(calls[0][3]["relations"]), 2)

        calls_del_tbl, _, _ = self._run_cli(
            ["delete-node", "--table", "legacy_tbl"],
            [{"attach": {"result": {"Nodes": [{"id": 99}]}}}],
        )
        self.assertEqual(calls_del_tbl[0][2], "/deleteNodes")
        self.assertEqual(calls_del_tbl[0][3], [{"label": "legacy_tbl"}])

        for bad_argv in [
            ["update-node", "--id", "-2", "--field", "users.bio"],
            ["delete-node", "--id", "-2", "--field", "users.bio"],
            ["update-relation", "--id", "-2", "--from", "orders.user_id"],
        ]:
            with self.assertRaisesRegex(RuntimeError, "--id must be >= 0"):
                self._run_cli(bad_argv, [])

    def test_inspect_rds_switches_db_and_dedups_tables(self):
        calls, out, _ = self._run_cli(
            ["inspect-rds", "--database", "analytics_demo", "--tables", "events,events", "--tables", "sessions"],
            [
                {"attach": {"result": "analytics_demo"}},
                {"attach": {"database": "analytics_demo", "result": ["events", "sessions"]}},
                {"attach": {"result": {"events": [{"Field": "id"}], "sessions": [{"Field": "id"}]}}},
            ],
        )
        self.assertEqual(calls[0][2], "/changeRdsDb?dbName=analytics_demo")
        self.assertEqual(calls[1][2], "/getTableMessage")
        self.assertEqual(calls[2][1:4], ("POST", "/getFieldMessage", ["events", "sessions"]))
        parsed = json.loads(out)
        self.assertEqual(parsed["database"], "analytics_demo")
        self.assertEqual(parsed["tables"], ["events", "sessions"])
        self.assertIn("events", parsed["fields"])

    def test_request_json_handles_non_200_status_code(self):
        class DummyResp:
            def __enter__(self):
                return self

            def __exit__(self, *args):
                return False

            def read(self):
                return b'{"status_code": 400, "status_msg": "bad input"}'

        with mock.patch("urllib.request.urlopen", return_value=DummyResp()):
            with self.assertRaisesRegex(RuntimeError, "bad input"):
                cli.request_json("http://127.0.0.1:8090", "GET", "/health")


if __name__ == "__main__":
    unittest.main()
