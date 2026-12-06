# SPDX-License-Identifier: Apache-2.0
import sys

from abundance_worker.cli import main

if sys.argv[1:2] == ["eval-gen"]:
    from abundance_worker.eval_gen import main as eval_gen_main

    raise SystemExit(eval_gen_main(sys.argv[2:]))
raise SystemExit(main())
