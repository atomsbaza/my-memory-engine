# mem command surface

33 commands: 21 legacy Python families + `init` + `doctor` + `embed` + `links` + `graph` + `outcome` + `ext` + `maintain` + `export` + `key` + `upgrade` + `ui`.

Generated from `cli.Manifest()` — edit internal/cli/cli.go, not this file.

| command | synopsis | help | surface |
|---|---|---|---|
| `context` | `[--project P] [--scope S] [--query Q] [--budget N] [--pack default|knapsack] [--as-of YYYY-MM-DD] [--with-external] [--no-touch] [--quiet]` | ดึงความจำที่เกี่ยวข้องกับงาน | legacy |
| `search` | `<query> [--scope S] [--layer L]... [--limit N] [--as-of YYYY-MM-DD] [--all] [--scores]` | ค้น record | legacy |
| `list` | `[--layer L] [--scope S] [--limit N] [--all] [--status ST]` | ไล่รายการ record | legacy |
| `show` | `[<id>] [--path P]` | เปิด record เต็ม | legacy |
| `links` | `<id> [--depth N] [--related] [--mentions] [--json]` | ดูว่า record เชื่อมกับตัวอื่นอย่างไร (supersede chain, evidence, body refs, mention, dangling) | engine |
| `graph` | `[--format html|json] [-o FILE] [--scope S] [--layer L] [--related] [--mentions] [--include-dangling]` | ส่งออกกราฟความเชื่อมโยงทั้ง corpus เป็น HTML viewer (offline) หรือ JSON | engine |
| `add` | `--layer L --scope S --file F [flags]` | เพิ่ม record ใหม่ | legacy |
| `touch` | `<id>` | อัปเดต last_used | legacy |
| `cite` | `<id>` | นับว่า record ถูกใช้จริง (uses +1) | legacy |
| `review` | `<id> --evidence E หรือ --stale [--days N] [--limit N] [--json]` | ปลด quarantine (ต้องมี --evidence) หรือรายงาน record เหลือที่ไม่ถูกใช้ (review --stale, read-only) | legacy |
| `supersede` | `<old> --with <new> [--no-commit]` | แทนที่ record เก่าด้วยอันใหม่ | legacy |
| `verify` | `[--check-external]` | ตรวจ schema/secret/path/dup/index | legacy |
| `reindex` | `[--full]` | สร้าง index ใหม่ (derived) | legacy |
| `archive` | `[--threshold F] [--dry-run]` | ย้าย record ที่ retention score ต่ำไป _archive/<layer>/ (status=archived) | legacy |
| `promote` | `[--min-uses N] [--force] [--dry-run] [--scan] [--notify]` | เลื่อน lesson ที่พิสูจน์แล้วเป็น rule (uses/successes ผ่านเกณฑ์) | legacy |
| `compact` | `[--days N] [--min-group N] [--dry-run]` | รวม handoff เก่าเป็น knowledge เดียวต่อ scope (sleep-time compaction) | legacy |
| `render` | `[--agent A]... [--dry-run] [--print]` | อัปเดต pointer block ในไฟล์ของแต่ละ agent | legacy |
| `sync` | `[-m MSG] [--no-push]` | commit + pull --rebase + push | legacy |
| `import` | `<kirocrew|dir|jsonl|bundle> [--path P] [--on-conflict skip|overwrite|supersede] [--apply]` | ดึงความจำจากระบบอื่น (เข้า repo นี้) | legacy |
| `export` | `[--format jsonl|bundle|md] [-o FILE] [--scope S] [--layer L]... [--all] [--include-private]` | ส่งออกความจำ (jsonl/bundle/md; ข้าม private/quarantine โดย default) | engine |
| `hook` | `--event E [--agent A] [--query Q] [--format F]` | entry point เดียวที่ harness เรียกเป็น hook | legacy |
| `stats` | `[--json]` | สถิติ + ความครอบคลุมของแต่ละ harness | legacy |
| `eval` | `[--days N] [--json] [--save-baseline] [--from-log] [--weights W]` | วัด recall@5/MRR/noise เทียบ eval/baseline.json (eval loop) | legacy |
| `mcp` | `[--agent A]` | รันเป็น MCP server บน stdio (harness เรียกเป็น tool) | legacy |
| `init` | `[PATH]` | สร้าง memory home ใหม่ (ไม่แตะ home เดิม) | engine |
| `doctor` | `—` | ตรวจความสอดคล้อง file ↔ index ↔ remote | engine |
| `embed` | `status [--json] | set <off|ollama|openai-local> [--model M] [--base-url U]` | ดู/ตั้ง embedding mode (off = default, ollama/openai-local = semantic search ท้องถิ่น) | engine |
| `outcome` | `<id> [--fixed T] [--missed T] [--note T]` | บันทึกผลที่วัดได้ของ record (observed = fixed/missed/note — SIM predicted vs observed; ไม่แตะ uses) | engine |
| `ext` | `add <name> <path> | list [--json] | rm <name> | reindex [<name>] [--full] | search <query> [--vault V] [--limit N] [--json]` | จัดการและค้นหา external markdown vault index (read-only) | engine |
| `maintain` | `[--dry-run] [--json]` | รัน sleep-time consolidation pipeline (verify + compact + archive + promote-scan + auto-link + reindex) | engine |
| `key` | `init [--out FILE] | status [--json]` | จัดการ AGE keypair สำหรับ record ที่ sensitivity=private | engine |
| `upgrade` | `[--check] [--version vX.Y.Z] [--dir DIR]` | ตรวจและอัปเดต binary mem/mem-install จาก GitHub Releases (ตรวจ SHA-256) | engine |
| `ui` | `[--port N] [--no-open] [--name LABEL]` | เปิดหน้าเว็บบนเครื่อง (127.0.0.1) สำหรับตรวจ recall และคัด record | engine |

Exit codes: `0` success · `1` failed check/generic failure · `2` unsafe input or usage error · `3` conflict (dedup block, supersede misuse, sync rebase conflict).
