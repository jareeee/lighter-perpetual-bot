# Regenerate the dummy parity fixtures with the private repo's Python
# reference. Only the dummy example strategies are used.
#   make fixtures-dummy PRIVATE_REPO=/path/to/quant-trading-2
.PHONY: fixtures-dummy
fixtures-dummy:
	@test -n "$(PRIVATE_REPO)" || { echo "set PRIVATE_REPO=/path/to/quant-trading-2" >&2; exit 2; }
	"$(PRIVATE_REPO)/.venv/bin/python" -I -B scripts/gen_dummy_fixtures.py --private-repo "$(PRIVATE_REPO)" --out internal/parity/testdata
