# Deployments are adopted by their on-chain sequence number (dseq).
terraform import akash_deployment.web 1785046161516

# Or, with an import block:
#
#   import {
#     to = akash_deployment.web
#     id = "1785046161516"
#   }
