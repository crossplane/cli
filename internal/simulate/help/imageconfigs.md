`--image-configs` takes a YAML file of ImageConfig manifests that rewrite
package paths for pulls, for both the render and the provider plans: the images
of the functions the render runs, except a project's embedded functions,
provider images, and a project's function and provider dependencies. When
simulating a project, it replaces the project's imageConfigs for those pulls
rather than adding to them; schema generation images still use the project's
imageConfigs, and without the flag the project's imageConfigs apply. A command
that takes files rather than a project uses only the flag's ImageConfigs, and
none without it; it never reads a project file in the current directory.

Some function images exist in no registry a simulation can pull from: a
`crossplane project run` control plane runs a project's embedded functions
from a local registry that only its nodes can reach. A command that takes
files rather than a project reads the cluster's own ImageConfigs to spot
those functions and runs their images straight from the local registry's
storage on this machine. `--local-registry=off` turns that off; it does
nothing when simulating a project, which builds its own functions.
