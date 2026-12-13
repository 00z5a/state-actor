package generator

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethdb"
	"github.com/ethereum/go-ethereum/ethdb/pebble"
	"github.com/holiman/uint256"

	"github.com/ethereum/state-actor/internal/templates"
)

// TestBinaryTrieIncludesPreAlloc checks that binary-trie mode emits the
// PreAlloc (--spec) entities: the root must equal the root of the same state
// given through GenesisAccounts/GenesisStorage/GenesisCode.
func TestBinaryTrieIncludesPreAlloc(t *testing.T) {
	eoa := common.HexToAddress("0x1111111111111111111111111111111111111111")
	contract := common.HexToAddress("0x2222222222222222222222222222222222222222")
	code := []byte{0x60, 0x00, 0x60, 0x00}
	// Slot 1 is in the account header stem, slot 0x1000 is outside it.
	slots := map[common.Hash]common.Hash{
		common.HexToHash("0x01"):   common.HexToHash("0xaa"),
		common.HexToHash("0x1000"): common.HexToHash("0xbb"),
	}
	withZero := map[common.Hash]common.Hash{common.HexToHash("0x02"): {}}
	for k, v := range slots {
		withZero[k] = v
	}
	account := func(balance uint64, codeHash []byte) *types.StateAccount {
		return &types.StateAccount{Balance: uint256.NewInt(balance), Root: types.EmptyRootHash, CodeHash: codeHash}
	}
	generate := func(cfg Config) *Stats {
		t.Helper()
		cfg.DBPath = filepath.Join(t.TempDir(), "db")
		cfg.TrieMode = TrieModeBinary
		gen, err := New(cfg)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer gen.Close()
		stats, err := gen.Generate()
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		return stats
	}

	want := generate(Config{
		GenesisAccounts: map[common.Address]*types.StateAccount{
			eoa:      account(1000, types.EmptyCodeHash.Bytes()),
			contract: account(0, crypto.Keccak256(code)),
		},
		GenesisCode:    map[common.Address][]byte{contract: code},
		GenesisStorage: map[common.Address]map[common.Hash]common.Hash{contract: slots},
	})
	got := generate(Config{
		PreAlloc: []templates.PreAllocEntity{
			{Address: eoa, Account: account(1000, types.EmptyCodeHash.Bytes())},
			{Address: contract, Account: account(0, crypto.Keccak256(code)), Code: code, Storage: storageMap(withZero)},
		},
	})

	if got.StateRoot != want.StateRoot {
		t.Errorf("state root: got %s, want %s", got.StateRoot, want.StateRoot)
	}
	if got.AccountsCreated != 1 || got.ContractsCreated != 1 || got.StorageSlotsCreated != 2 {
		t.Errorf("stats: got %d accounts, %d contracts, %d slots; want 1, 1, 2",
			got.AccountsCreated, got.ContractsCreated, got.StorageSlotsCreated)
	}
}

// TestBinaryTrieTargetSizeKeepsPreAlloc checks that the --target-size trim of
// binary-trie mode does not cut into the PreAlloc (--spec) entities.
func TestBinaryTrieTargetSizeKeepsPreAlloc(t *testing.T) {
	slots := make(map[common.Hash]common.Hash, 3000)
	for i := range 3000 {
		// Hashed keys, like ERC-20 balances: every slot gets its own stem.
		slots[crypto.Keccak256Hash([]byte{byte(i >> 8), byte(i)})] = common.HexToHash("0xaa")
	}
	root := func(targetSize uint64) common.Hash {
		t.Helper()
		gen, err := New(Config{
			DBPath:     filepath.Join(t.TempDir(), "db"),
			TrieMode:   TrieModeBinary,
			TargetSize: targetSize,
			PreAlloc: []templates.PreAllocEntity{{
				Address: common.HexToAddress("0x2222222222222222222222222222222222222222"),
				Account: &types.StateAccount{Balance: uint256.NewInt(1), Root: types.EmptyRootHash, CodeHash: types.EmptyCodeHash.Bytes()},
				Storage: storageMap(slots),
			}},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer gen.Close()
		stats, err := gen.Generate()
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		return stats.StateRoot
	}

	if want, got := root(0), root(16<<10); got != want {
		t.Errorf("state root with a target below the spec size: got %s, want %s", got, want)
	}
}

// TestStoppableIteratorContinuesWithPinned runs on Pebble, whose Key returns
// the first key already before the first Next.
func TestStoppableIteratorContinuesWithPinned(t *testing.T) {
	db := func(keys ...string) ethdb.KeyValueStore {
		t.Helper()
		db, err := pebble.New(t.TempDir(), 16, 16, "", false)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		for _, k := range keys {
			if err := db.Put([]byte(k), nil); err != nil {
				t.Fatal(err)
			}
		}
		return db
	}
	all, pinned := db("a", "b", "c", "d", "e"), db("a", "d")

	for stopAfter, want := range map[int]string{0: "ad", 2: "abd"} {
		read := 0
		it := &stoppableIterator{
			Iterator:   all.NewIterator(nil, nil),
			shouldStop: func() bool { return read == stopAfter },
			pinned:     func(start []byte) ethdb.Iterator { return pinned.NewIterator(nil, start) },
		}
		var got string
		for it.Next() {
			got += string(it.Key())
			read++
		}
		it.Release()
		if got != want {
			t.Errorf("stop after %d: got %q, want %q", stopAfter, got, want)
		}
	}
}

// TestBinaryTrieRejectsOversizedBalance checks that a spec balance the trie
// cannot hold is an error, not a different balance.
func TestBinaryTrieRejectsOversizedBalance(t *testing.T) {
	gen, err := New(Config{
		DBPath:   filepath.Join(t.TempDir(), "db"),
		TrieMode: TrieModeBinary,
		PreAlloc: []templates.PreAllocEntity{{
			Address: common.HexToAddress("0x1111111111111111111111111111111111111111"),
			Account: &types.StateAccount{
				Balance:  new(uint256.Int).Lsh(uint256.NewInt(1), 128),
				Root:     types.EmptyRootHash,
				CodeHash: types.EmptyCodeHash.Bytes(),
			},
		}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer gen.Close()
	if _, err := gen.Generate(); err == nil || !strings.Contains(err.Error(), "16-byte balance") {
		t.Fatalf("Generate: got %v, want a balance size error", err)
	}
}
